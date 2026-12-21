package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/zclconf/go-cty/cty"
	_ "modernc.org/sqlite"
)

// NewSQLiteBundle creates a Bundle backed by SQLite at the given path
func NewSQLiteBundle(dbPath string) (*Bundle, error) {
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// SQLite only supports one writer at a time; limit the pool to a single
	// connection so concurrent goroutines serialize through database/sql
	// instead of getting SQLITE_BUSY.
	db.SetMaxOpenConns(1)

	if err := RunMigrations(db, DialectSQLite); err != nil {
		db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	batchingEvents := NewBatchingEventStore(&SQLiteEventStore{db: db})
	return &Bundle{
		Missions:    &SQLiteMissionStore{db: db},
		Runtime:     &SQLiteRuntimeStore{db: db},
		Datasets:    &SQLiteDatasetStore{db: db},
		Sessions:    &redactingSessionStore{SessionStore: &SQLiteSessionStore{db: db}},
		Events:      batchingEvents,
		Costs:       &SQLiteCostStore{db: db},
		HumanInputs: &SQLiteHumanInputStore{db: db},
		closer: func() error {
			batchingEvents.Close()
			return db.Close()
		},
	}, nil
}

// =============================================================================
// SQLiteMissionStore
// =============================================================================

type SQLiteMissionStore struct {
	db *sql.DB
}

func (s *SQLiteMissionStore) CreateMission(name, threadID string, inputsJSON, configJSON string) (string, error) {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO missions (id, mission_name, thread_id, input_values_json, config_json, started_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, name, threadID, inputsJSON, configJSON, tsNow(),
	)
	if err != nil {
		return "", fmt.Errorf("create mission: %w", err)
	}
	return id, nil
}

func (s *SQLiteMissionStore) CreateMissionForLaunch(parentRunID, launchID, name, threadID, inputsJSON, configJSON string) (string, error) {
	if parentRunID == "" || launchID == "" {
		return "", fmt.Errorf("parent run ID and launch ID are required")
	}
	id := MissionIDForLaunch(parentRunID, launchID)
	_, err := s.db.Exec(
		`INSERT INTO missions (id, mission_name, thread_id, input_values_json, config_json, started_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		id, name, threadID, inputsJSON, configJSON, tsNow(),
	)
	if err != nil {
		return "", fmt.Errorf("create launched mission: %w", err)
	}
	if threadID != "" {
		if _, err := s.db.Exec(`UPDATE missions SET thread_id = ? WHERE id = ? AND thread_id = ''`, threadID, id); err != nil {
			return "", fmt.Errorf("attach launched mission thread: %w", err)
		}
	}
	record, err := s.GetMission(id)
	if err != nil {
		return "", fmt.Errorf("read launched mission: %w", err)
	}
	if record.MissionName != name || record.ThreadID != threadID || record.InputValuesJSON != inputsJSON || record.ConfigJSON != configJSON {
		return "", fmt.Errorf("launch %q for parent %q conflicts with existing mission %q", launchID, parentRunID, id)
	}
	return id, nil
}

func (s *SQLiteMissionStore) UpdateMissionStatus(id, status string) error {
	var finishedAt *string
	if status == "completed" || status == "failed" {
		s := tsNow()
		finishedAt = &s
	}
	_, err := s.db.Exec(
		`UPDATE missions SET status = ?, finished_at = ? WHERE id = ?`,
		status, finishedAt, id,
	)
	return err
}

func (s *SQLiteMissionStore) CreateTask(missionID, taskName, configJSON string) (string, error) {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO mission_tasks (id, mission_id, task_name, config_json, started_at) VALUES (?, ?, ?, ?, ?)`,
		id, missionID, taskName, configJSON, tsNow(),
	)
	if err != nil {
		return "", fmt.Errorf("create task: %w", err)
	}
	return id, nil
}

func (s *SQLiteMissionStore) UpdateTaskStatus(id, status string, outputJSON, errMsg *string) error {
	var finishedAt *string
	if status == "completed" || status == "failed" {
		s := tsNow()
		finishedAt = &s
	}
	_, err := s.db.Exec(
		`UPDATE mission_tasks SET status = ?, output_json = ?, error = ?, finished_at = ? WHERE id = ?`,
		status, outputJSON, errMsg, finishedAt, id,
	)
	return err
}

func (s *SQLiteMissionStore) UpdateTaskSummary(id, summary string) error {
	_, err := s.db.Exec(`UPDATE mission_tasks SET summary = ? WHERE id = ?`, summary, id)
	return err
}

func (s *SQLiteMissionStore) UpdateTaskStatusCAS(id, expectedOldStatus, newStatus string, outputJSON, errMsg *string) (bool, error) {
	var finishedAt *string
	if newStatus == "completed" || newStatus == "failed" {
		s := tsNow()
		finishedAt = &s
	}
	result, err := s.db.Exec(
		`UPDATE mission_tasks SET status = ?, output_json = ?, error = ?, finished_at = ? WHERE id = ? AND status = ?`,
		newStatus, outputJSON, errMsg, finishedAt, id, expectedOldStatus,
	)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

func (s *SQLiteMissionStore) UpdateMissionStatusCAS(id, expectedOldStatus, newStatus string) (bool, error) {
	var finishedAt *string
	if newStatus == "completed" || newStatus == "failed" {
		s := tsNow()
		finishedAt = &s
	}
	result, err := s.db.Exec(
		`UPDATE missions SET status = ?, finished_at = ? WHERE id = ? AND status = ?`,
		newStatus, finishedAt, id, expectedOldStatus,
	)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

func (s *SQLiteMissionStore) GetTasksByMission(missionID string) ([]MissionTask, error) {
	rows, err := s.db.Query(
		`SELECT id, mission_id, task_name, status, config_json, started_at, finished_at, output_json, summary, error FROM mission_tasks WHERE mission_id = ?`,
		missionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tasks []MissionTask
	for rows.Next() {
		var t MissionTask
		var configJSON sql.NullString
		var startedAtStr, finishedAtStr sql.NullString
		var outputJSON, summary, errMsg sql.NullString

		if err := rows.Scan(&t.ID, &t.MissionID, &t.TaskName, &t.Status, &configJSON, &startedAtStr, &finishedAtStr, &outputJSON, &summary, &errMsg); err != nil {
			return nil, err
		}

		if configJSON.Valid {
			t.ConfigJSON = configJSON.String
		}
		t.StartedAt, _ = tsParseNull(startedAtStr)
		t.FinishedAt, _ = tsParseNull(finishedAtStr)
		if outputJSON.Valid {
			t.OutputJSON = &outputJSON.String
		}
		if summary.Valid {
			t.Summary = &summary.String
		}
		if errMsg.Valid {
			t.Error = &errMsg.String
		}

		tasks = append(tasks, t)
	}
	return tasks, nil
}

func (s *SQLiteMissionStore) StoreTaskOutput(taskID string, datasetName *string, datasetIndex *int, itemID *string, outputJSON string) error {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO task_outputs (id, task_id, dataset_name, dataset_index, item_id, output_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, taskID, datasetName, datasetIndex, itemID, outputJSON, tsNow(),
	)
	return err
}

func (s *SQLiteMissionStore) GetTask(id string) (*MissionTask, error) {
	var t MissionTask
	var configJSON sql.NullString
	var startedAtStr, finishedAtStr sql.NullString
	var outputJSON, summary, errMsg sql.NullString

	err := s.db.QueryRow(
		`SELECT id, mission_id, task_name, status, config_json, started_at, finished_at, output_json, summary, error FROM mission_tasks WHERE id = ?`,
		id,
	).Scan(&t.ID, &t.MissionID, &t.TaskName, &t.Status, &configJSON, &startedAtStr, &finishedAtStr, &outputJSON, &summary, &errMsg)
	if err != nil {
		return nil, fmt.Errorf("task %q not found: %w", id, err)
	}

	if configJSON.Valid {
		t.ConfigJSON = configJSON.String
	}
	t.StartedAt, _ = tsParseNull(startedAtStr)
	t.FinishedAt, _ = tsParseNull(finishedAtStr)
	if outputJSON.Valid {
		t.OutputJSON = &outputJSON.String
	}
	if summary.Valid {
		t.Summary = &summary.String
	}
	if errMsg.Valid {
		t.Error = &errMsg.String
	}

	return &t, nil
}

func (s *SQLiteMissionStore) GetTaskByName(missionID, taskName string) (*MissionTask, error) {
	var t MissionTask
	var configJSON sql.NullString
	var startedAtStr, finishedAtStr sql.NullString
	var outputJSON, summary, errMsg sql.NullString

	err := s.db.QueryRow(
		`SELECT id, mission_id, task_name, status, config_json, started_at, finished_at, output_json, summary, error FROM mission_tasks WHERE mission_id = ? AND task_name = ?`,
		missionID, taskName,
	).Scan(&t.ID, &t.MissionID, &t.TaskName, &t.Status, &configJSON, &startedAtStr, &finishedAtStr, &outputJSON, &summary, &errMsg)
	if err != nil {
		return nil, fmt.Errorf("task '%s' not found: %w", taskName, err)
	}

	if configJSON.Valid {
		t.ConfigJSON = configJSON.String
	}
	t.StartedAt, _ = tsParseNull(startedAtStr)
	t.FinishedAt, _ = tsParseNull(finishedAtStr)
	if outputJSON.Valid {
		t.OutputJSON = &outputJSON.String
	}
	if summary.Valid {
		t.Summary = &summary.String
	}
	if errMsg.Valid {
		t.Error = &errMsg.String
	}

	return &t, nil
}

func (s *SQLiteMissionStore) GetMission(id string) (*MissionRecord, error) {
	var m MissionRecord
	var inputsJSON, configJSON sql.NullString
	var startedAtStr string
	var finishedAtStr sql.NullString

	err := s.db.QueryRow(
		`SELECT id, thread_id, mission_name, status, input_values_json, config_json, started_at, finished_at FROM missions WHERE id = ?`,
		id,
	).Scan(&m.ID, &m.ThreadID, &m.MissionName, &m.Status, &inputsJSON, &configJSON, &startedAtStr, &finishedAtStr)
	if err != nil {
		return nil, fmt.Errorf("mission not found: %w", err)
	}

	m.StartedAt, _ = tsParse(startedAtStr)
	if inputsJSON.Valid {
		m.InputValuesJSON = inputsJSON.String
	}
	if configJSON.Valid {
		m.ConfigJSON = configJSON.String
	}
	m.FinishedAt, _ = tsParseNull(finishedAtStr)

	return &m, nil
}

func (s *SQLiteMissionStore) GetTaskOutputs(taskID string) ([]TaskOutputRow, error) {
	rows, err := s.db.Query(
		`SELECT id, task_id, dataset_name, dataset_index, item_id, output_json, created_at FROM task_outputs WHERE task_id = ? ORDER BY dataset_index ASC, created_at ASC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var outputs []TaskOutputRow
	for rows.Next() {
		var o TaskOutputRow
		var datasetName, itemID, outputJSON sql.NullString
		var datasetIndex sql.NullInt64
		var createdAtStr string

		if err := rows.Scan(&o.ID, &o.TaskID, &datasetName, &datasetIndex, &itemID, &outputJSON, &createdAtStr); err != nil {
			return nil, err
		}
		o.CreatedAt, _ = tsParse(createdAtStr)

		if datasetName.Valid {
			o.DatasetName = &datasetName.String
		}
		if datasetIndex.Valid {
			idx := int(datasetIndex.Int64)
			o.DatasetIndex = &idx
		}
		if itemID.Valid {
			o.ItemID = &itemID.String
		}
		if outputJSON.Valid {
			o.OutputJSON = outputJSON.String
		}

		outputs = append(outputs, o)
	}
	return outputs, nil
}

// =============================================================================
// SQLiteSessionStore
// =============================================================================

type SQLiteSessionStore struct {
	db *sql.DB
}

func (s *SQLiteSessionStore) CreateSession(taskID, role, agentName, model string, iterationIndex *int) (string, error) {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO sessions (id, task_id, role, agent_name, model, iteration_index, started_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, taskID, role, agentName, model, iterationIndex, tsNow(),
	)
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	return id, nil
}

func (s *SQLiteSessionStore) CompleteSession(id string, err error) {
	status := "completed"
	if err != nil {
		status = "failed"
	}
	s.db.Exec(
		`UPDATE sessions SET status = ?, finished_at = ? WHERE id = ?`,
		status, tsNow(), id,
	)
}

func (s *SQLiteSessionStore) ReopenSession(id string) {
	s.db.Exec(`UPDATE sessions SET status = 'running', finished_at = NULL WHERE id = ?`, id)
}

func (s *SQLiteSessionStore) AppendMessage(sessionID, role, content string, createdAt, completedAt time.Time) error {
	_, err := s.db.Exec(
		`INSERT INTO session_messages (session_id, role, content, created_at, completed_at) VALUES (?, ?, ?, ?, ?)`,
		sessionID, role, content, tsFrom(createdAt), tsFrom(completedAt),
	)
	return err
}

func (s *SQLiteSessionStore) AppendStructuredMessage(sessionID, role, content string, parts []MessagePart, createdAt, completedAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.Exec(
		`INSERT INTO session_messages (session_id, role, content, created_at, completed_at) VALUES (?, ?, ?, ?, ?)`,
		sessionID, role, content, tsFrom(createdAt), tsFrom(completedAt),
	)
	if err != nil {
		return fmt.Errorf("insert session_message: %w", err)
	}
	msgID, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("last insert id: %w", err)
	}

	if err := insertPartsSQLite(tx, msgID, parts); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func insertPartsSQLite(tx *sql.Tx, msgID int64, parts []MessagePart) error {
	if len(parts) == 0 {
		return nil
	}
	stmt, err := tx.Prepare(`INSERT INTO session_message_parts (
		message_id, position, type,
		text,
		tool_use_id, tool_name, tool_input_json, thought_signature, is_error,
		image_data, image_media_type,
		document_data, document_media_type, document_filename,
		thinking_signature, thinking_redacted_data, provider_id, encrypted_content,
		provider_name, provider_type, provider_data_json
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare part insert: %w", err)
	}
	defer stmt.Close()

	for i, p := range parts {
		var isErr sql.NullBool
		if p.IsError != nil {
			isErr = sql.NullBool{Bool: *p.IsError, Valid: true}
		}
		var thoughtSig interface{}
		if len(p.ThoughtSignature) > 0 {
			thoughtSig = p.ThoughtSignature
		}
		if _, err := stmt.Exec(
			msgID, i, p.Type,
			nullIfEmpty(p.Text),
			nullIfEmpty(p.ToolUseID), nullIfEmpty(p.ToolName), nullIfEmpty(p.ToolInputJSON), thoughtSig, isErr,
			nullIfEmpty(p.ImageData), nullIfEmpty(p.ImageMediaType),
			nullIfEmpty(p.DocumentData), nullIfEmpty(p.DocumentMediaType), nullIfEmpty(p.DocumentFilename),
			nullIfEmpty(p.ThinkingSignature), nullIfEmpty(p.ThinkingRedactedData), nullIfEmpty(p.ProviderID), nullIfEmpty(p.EncryptedContent),
			nullIfEmpty(p.ProviderName), nullIfEmpty(p.ProviderType), nullIfEmpty(p.ProviderDataJSON),
		); err != nil {
			return fmt.Errorf("insert part %d: %w", i, err)
		}
	}
	return nil
}

func (s *SQLiteSessionStore) GetMessages(sessionID string) ([]SessionMessage, error) {
	rows, err := s.db.Query(
		`SELECT id, role, content, created_at, completed_at FROM session_messages WHERE session_id = ? ORDER BY id`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []SessionMessage
	for rows.Next() {
		var m SessionMessage
		var createdAtStr string
		var completedAtStr sql.NullString
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &createdAtStr, &completedAtStr); err != nil {
			return nil, err
		}
		m.CreatedAt, _ = tsParse(createdAtStr)
		if completedAtStr.Valid {
			m.CompletedAt, _ = tsParse(completedAtStr.String)
		} else {
			m.CompletedAt = m.CreatedAt
		}
		msgs = append(msgs, m)
	}
	return msgs, nil
}

func (s *SQLiteSessionStore) GetStructuredMessages(sessionID string) ([]StructuredMessage, error) {
	// Single LEFT JOIN to avoid N+1 — one query for the whole session
	// regardless of message count.
	rows, err := s.db.Query(`SELECT
		m.id, m.role, m.content,
		p.type,
		p.text,
		p.tool_use_id, p.tool_name, p.tool_input_json, p.thought_signature, p.is_error,
		p.image_data, p.image_media_type,
		p.document_data, p.document_media_type, p.document_filename,
		p.thinking_signature, p.thinking_redacted_data, p.provider_id, p.encrypted_content,
		p.provider_name, p.provider_type, p.provider_data_json
		FROM session_messages m
		LEFT JOIN session_message_parts p ON p.message_id = m.id
		WHERE m.session_id = ?
		ORDER BY m.id, p.position`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []StructuredMessage
	var current *StructuredMessage
	for rows.Next() {
		var (
			msgID                            int
			role, content                    string
			pType                            sql.NullString
			text, tuID, tuName, tuInput      sql.NullString
			thoughtSig                       []byte
			isErr                            sql.NullBool
			imgData, imgMedia                sql.NullString
			docData, docMedia, docFilename   sql.NullString
			thSig, thRed, provID, encContent sql.NullString
			provName, provType, provData     sql.NullString
		)
		if err := rows.Scan(
			&msgID, &role, &content,
			&pType,
			&text,
			&tuID, &tuName, &tuInput, &thoughtSig, &isErr,
			&imgData, &imgMedia,
			&docData, &docMedia, &docFilename,
			&thSig, &thRed, &provID, &encContent,
			&provName, &provType, &provData,
		); err != nil {
			return nil, err
		}
		if current == nil || current.ID != msgID {
			msgs = append(msgs, StructuredMessage{ID: msgID, Role: role, Content: content})
			current = &msgs[len(msgs)-1]
		}
		if !pType.Valid {
			// LEFT JOIN: no parts for this message (legacy row).
			continue
		}
		current.Parts = append(current.Parts, scanMessagePart(pType.String, text, tuID, tuName, tuInput, thoughtSig, isErr, imgData, imgMedia, docData, docMedia, docFilename, thSig, thRed, provID, encContent, provName, provType, provData))
	}
	return msgs, rows.Err()
}

func scanMessagePart(
	pType string,
	text, tuID, tuName, tuInput sql.NullString,
	thoughtSig []byte,
	isErr sql.NullBool,
	imgData, imgMedia, docData, docMedia, docFilename, thSig, thRed, provID, encContent, provName, provType, provData sql.NullString,
) MessagePart {
	p := MessagePart{
		Type:                 pType,
		Text:                 text.String,
		ToolUseID:            tuID.String,
		ToolName:             tuName.String,
		ToolInputJSON:        tuInput.String,
		ThoughtSignature:     thoughtSig,
		ImageData:            imgData.String,
		ImageMediaType:       imgMedia.String,
		DocumentData:         docData.String,
		DocumentMediaType:    docMedia.String,
		DocumentFilename:     docFilename.String,
		ThinkingSignature:    thSig.String,
		ThinkingRedactedData: thRed.String,
		ProviderID:           provID.String,
		EncryptedContent:     encContent.String,
		ProviderName:         provName.String,
		ProviderType:         provType.String,
		ProviderDataJSON:     provData.String,
	}
	if isErr.Valid {
		b := isErr.Bool
		p.IsError = &b
	}
	return p
}

func (s *SQLiteSessionStore) GetSessionsByTask(taskID string) ([]SessionInfo, error) {
	rows, err := s.db.Query(
		`SELECT id, task_id, role, agent_name, model, status, iteration_index, started_at, finished_at FROM sessions WHERE task_id = ?`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sessions []SessionInfo
	for rows.Next() {
		var si SessionInfo
		var taskIDNull, agentName sql.NullString
		var iterIdx sql.NullInt64
		var startedAtStr string
		var finishedAtStr sql.NullString
		if err := rows.Scan(&si.ID, &taskIDNull, &si.Role, &agentName, &si.Model, &si.Status, &iterIdx, &startedAtStr, &finishedAtStr); err != nil {
			return nil, err
		}
		si.StartedAt, _ = tsParse(startedAtStr)
		if taskIDNull.Valid {
			si.TaskID = taskIDNull.String
		}
		if agentName.Valid {
			si.AgentName = agentName.String
		}
		if iterIdx.Valid {
			idx := int(iterIdx.Int64)
			si.IterationIndex = &idx
		}
		si.FinishedAt, _ = tsParseNull(finishedAtStr)
		sessions = append(sessions, si)
	}
	return sessions, nil
}

func (s *SQLiteSessionStore) StoreToolResult(taskID, sessionID, toolCallId, toolName, inputParams, rawData string, startedAt, finishedAt time.Time) error {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO tool_results (id, task_id, session_id, tool_call_id, tool_name, input_params, raw_data, status, started_at, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'completed', ?, ?)`,
		id, taskID, sessionID, toolCallId, toolName, inputParams, rawData, tsFrom(startedAt), tsFrom(finishedAt),
	)
	return err
}

func (s *SQLiteSessionStore) StartToolCall(taskID, sessionID, toolCallId, toolName, inputParams string) (string, error) {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO tool_results (id, task_id, session_id, tool_call_id, tool_name, input_params, status, started_at) VALUES (?, ?, ?, ?, ?, ?, 'started', ?)`,
		id, taskID, sessionID, toolCallId, toolName, inputParams, tsNow(),
	)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *SQLiteSessionStore) CompleteToolCall(id, rawData string) error {
	_, err := s.db.Exec(
		`UPDATE tool_results SET status = 'completed', raw_data = ?, finished_at = ? WHERE id = ?`,
		rawData, tsNow(), id,
	)
	return err
}

func (s *SQLiteSessionStore) GetToolResultsByTask(taskID string) ([]ToolResult, error) {
	rows, err := s.db.Query(
		`SELECT id, task_id, session_id, COALESCE(tool_call_id, ''), tool_name, input_params, raw_data, COALESCE(status, 'completed'), started_at, COALESCE(finished_at, started_at) FROM tool_results WHERE task_id = ? ORDER BY started_at`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []ToolResult
	for rows.Next() {
		var tr ToolResult
		var inputParams, rawData sql.NullString
		var startedAtStr, finishedAtStr string
		if err := rows.Scan(&tr.ID, &tr.TaskID, &tr.SessionID, &tr.ToolCallId, &tr.ToolName, &inputParams, &rawData, &tr.Status, &startedAtStr, &finishedAtStr); err != nil {
			return nil, err
		}
		tr.InputParams = inputParams.String
		tr.RawData = rawData.String
		tr.StartedAt, _ = time.Parse(tsFormat, startedAtStr)
		tr.FinishedAt, _ = time.Parse(tsFormat, finishedAtStr)
		results = append(results, tr)
	}
	return results, nil
}

func (s *SQLiteSessionStore) CreateChatSession(agentName, model string) (string, error) {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO sessions (id, role, agent_name, model, started_at) VALUES (?, 'chat', ?, ?, ?)`,
		id, agentName, model, tsNow(),
	)
	if err != nil {
		return "", fmt.Errorf("create chat session: %w", err)
	}
	return id, nil
}

func (s *SQLiteSessionStore) ListChatSessions(agentName string, limit, offset int) ([]SessionInfo, int, error) {
	// Count total
	var total int
	countQuery := `SELECT COUNT(*) FROM sessions WHERE role = 'chat' AND status != 'completed' AND COALESCE(SUBSTR(agent_name, 1, 16), '') != 'cc_conversation:'`
	args := []any{}
	if agentName != "" {
		countQuery += ` AND agent_name = ?`
		args = append(args, agentName)
	}
	if err := s.db.QueryRow(countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count chat sessions: %w", err)
	}

	// Fetch page
	query := `SELECT id, role, agent_name, model, status, started_at, finished_at FROM sessions WHERE role = 'chat' AND status != 'completed' AND COALESCE(SUBSTR(agent_name, 1, 16), '') != 'cc_conversation:'`
	fetchArgs := []any{}
	if agentName != "" {
		query += ` AND agent_name = ?`
		fetchArgs = append(fetchArgs, agentName)
	}
	query += ` ORDER BY started_at DESC LIMIT ? OFFSET ?`
	fetchArgs = append(fetchArgs, limit, offset)

	rows, err := s.db.Query(query, fetchArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var sessions []SessionInfo
	for rows.Next() {
		var si SessionInfo
		var agName sql.NullString
		var startedAtStr sql.NullString
		var finishedAtStr sql.NullString
		if err := rows.Scan(&si.ID, &si.Role, &agName, &si.Model, &si.Status, &startedAtStr, &finishedAtStr); err != nil {
			return nil, 0, err
		}
		if t, _ := tsParseNull(startedAtStr); t != nil {
			si.StartedAt = *t
		}
		if agName.Valid {
			si.AgentName = agName.String
		}
		si.FinishedAt, _ = tsParseNull(finishedAtStr)
		sessions = append(sessions, si)
	}
	return sessions, total, nil
}

func (s *SQLiteSessionStore) ListAgentConversations(agentName string, limit int) ([]SessionInfo, error) {
	rows, err := s.db.Query(`SELECT id, role, agent_name, model, status, started_at, finished_at
		FROM sessions WHERE role = 'chat' AND agent_name = ? ORDER BY started_at DESC LIMIT ?`, agentName, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []SessionInfo
	for rows.Next() {
		var si SessionInfo
		var agName, startedAt, finishedAt sql.NullString
		if err := rows.Scan(&si.ID, &si.Role, &agName, &si.Model, &si.Status, &startedAt, &finishedAt); err != nil {
			return nil, err
		}
		si.AgentName = agName.String
		if value, _ := tsParseNull(startedAt); value != nil {
			si.StartedAt = *value
		}
		si.FinishedAt, _ = tsParseNull(finishedAt)
		sessions = append(sessions, si)
	}
	return sessions, rows.Err()
}

// =============================================================================
// SQLiteDatasetStore
// =============================================================================

type SQLiteDatasetStore struct {
	db *sql.DB
}

func (s *SQLiteDatasetStore) CreateDataset(missionID, name, description string) (string, error) {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO datasets (id, mission_id, name, description, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, missionID, name, description, tsNow(),
	)
	if err != nil {
		return "", fmt.Errorf("create dataset: %w", err)
	}
	return id, nil
}

func (s *SQLiteDatasetStore) AddItems(datasetID string, items []cty.Value) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Get current max index
	var maxIndex int
	row := tx.QueryRow(`SELECT COALESCE(MAX(item_index), -1) FROM dataset_items WHERE dataset_id = ?`, datasetID)
	row.Scan(&maxIndex)

	stmt, err := tx.Prepare(`INSERT INTO dataset_items (dataset_id, item_index, item_json) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for i, item := range items {
		itemJSON, err := json.Marshal(ctyValueToGo(item))
		if err != nil {
			return fmt.Errorf("marshal item %d: %w", i, err)
		}
		if _, err := stmt.Exec(datasetID, maxIndex+1+i, string(itemJSON)); err != nil {
			return fmt.Errorf("insert item %d: %w", i, err)
		}
	}

	// Update item count
	tx.Exec(`UPDATE datasets SET item_count = (SELECT COUNT(*) FROM dataset_items WHERE dataset_id = ?) WHERE id = ?`,
		datasetID, datasetID)

	return tx.Commit()
}

func (s *SQLiteDatasetStore) SetItems(datasetID string, items []cty.Value) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Delete existing items
	if _, err := tx.Exec(`DELETE FROM dataset_items WHERE dataset_id = ?`, datasetID); err != nil {
		return fmt.Errorf("clear items: %w", err)
	}

	stmt, err := tx.Prepare(`INSERT INTO dataset_items (dataset_id, item_index, item_json) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for i, item := range items {
		itemJSON, err := json.Marshal(ctyValueToGo(item))
		if err != nil {
			return fmt.Errorf("marshal item %d: %w", i, err)
		}
		if _, err := stmt.Exec(datasetID, i, string(itemJSON)); err != nil {
			return fmt.Errorf("insert item %d: %w", i, err)
		}
	}

	// Update item count
	tx.Exec(`UPDATE datasets SET item_count = ? WHERE id = ?`, len(items), datasetID)

	return tx.Commit()
}

func (s *SQLiteDatasetStore) GetItems(datasetID string, offset, limit int) ([]cty.Value, error) {
	rows, err := s.db.Query(
		`SELECT item_json FROM dataset_items WHERE dataset_id = ? ORDER BY item_index LIMIT ? OFFSET ?`,
		datasetID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []cty.Value
	for rows.Next() {
		var itemJSON string
		if err := rows.Scan(&itemJSON); err != nil {
			return nil, err
		}
		items = append(items, goJSONToCty(itemJSON))
	}
	return items, nil
}

func (s *SQLiteDatasetStore) GetItemCount(datasetID string) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM dataset_items WHERE dataset_id = ?`, datasetID).Scan(&count)
	return count, err
}

func (s *SQLiteDatasetStore) GetSample(datasetID string, count int) ([]cty.Value, error) {
	rows, err := s.db.Query(
		`SELECT item_json FROM dataset_items WHERE dataset_id = ? ORDER BY RANDOM() LIMIT ?`,
		datasetID, count,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []cty.Value
	for rows.Next() {
		var itemJSON string
		if err := rows.Scan(&itemJSON); err != nil {
			return nil, err
		}
		items = append(items, goJSONToCty(itemJSON))
	}
	return items, nil
}

func (s *SQLiteDatasetStore) GetDatasetByName(missionID, name string) (string, error) {
	var id string
	err := s.db.QueryRow(
		`SELECT id FROM datasets WHERE mission_id = ? AND name = ?`,
		missionID, name,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("dataset '%s' not found: %w", name, err)
	}
	return id, nil
}

func (s *SQLiteDatasetStore) ListDatasets(missionID string) ([]DatasetInfo, error) {
	rows, err := s.db.Query(
		`SELECT id, name, description, item_count FROM datasets WHERE mission_id = ?`,
		missionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var infos []DatasetInfo
	for rows.Next() {
		var info DatasetInfo
		var desc sql.NullString
		if err := rows.Scan(&info.ID, &info.Name, &desc, &info.ItemCount); err != nil {
			return nil, err
		}
		if desc.Valid {
			info.Description = desc.String
		}
		infos = append(infos, info)
	}
	return infos, nil
}

func (s *SQLiteDatasetStore) LockDataset(datasetID string) error {
	_, err := s.db.Exec(`UPDATE datasets SET locked = 1 WHERE id = ?`, datasetID)
	return err
}

func (s *SQLiteDatasetStore) IsDatasetLocked(datasetID string) (bool, error) {
	var locked int
	err := s.db.QueryRow(`SELECT locked FROM datasets WHERE id = ?`, datasetID).Scan(&locked)
	if err != nil {
		return false, err
	}
	return locked == 1, nil
}

func (s *SQLiteDatasetStore) GetItemsRaw(datasetID string, offset, limit int) ([]string, error) {
	rows, err := s.db.Query(
		`SELECT item_json FROM dataset_items WHERE dataset_id = ? ORDER BY item_index LIMIT ? OFFSET ?`,
		datasetID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []string
	for rows.Next() {
		var itemJSON string
		if err := rows.Scan(&itemJSON); err != nil {
			return nil, err
		}
		items = append(items, itemJSON)
	}
	return items, nil
}

// =============================================================================
// SQLiteMissionStore.ListMissions
// =============================================================================

func (s *SQLiteMissionStore) ListMissions(limit, offset int) ([]MissionRecord, int, error) {
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM missions`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count missions: %w", err)
	}

	rows, err := s.db.Query(
		`SELECT id, thread_id, mission_name, status, input_values_json, config_json, started_at, finished_at FROM missions ORDER BY started_at DESC, rowid DESC LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var missions []MissionRecord
	for rows.Next() {
		var m MissionRecord
		var inputsJSON, configJSON sql.NullString
		var startedAtStr string
		var finishedAtStr sql.NullString

		if err := rows.Scan(&m.ID, &m.ThreadID, &m.MissionName, &m.Status, &inputsJSON, &configJSON, &startedAtStr, &finishedAtStr); err != nil {
			return nil, 0, err
		}
		m.StartedAt, _ = tsParse(startedAtStr)
		if inputsJSON.Valid {
			m.InputValuesJSON = inputsJSON.String
		}
		if configJSON.Valid {
			m.ConfigJSON = configJSON.String
		}
		m.FinishedAt, _ = tsParseNull(finishedAtStr)
		missions = append(missions, m)
	}
	return missions, total, nil
}

func (s *SQLiteMissionStore) StoreTaskInput(taskID string, iterationIndex *int, objective string) error {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO task_inputs (id, task_id, iteration_index, objective, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, taskID, iterationIndex, objective, tsNow(),
	)
	return err
}

func (s *SQLiteMissionStore) GetTaskInputs(taskID string) ([]TaskInput, error) {
	rows, err := s.db.Query(
		`SELECT id, task_id, iteration_index, objective, created_at FROM task_inputs WHERE task_id = ? ORDER BY iteration_index ASC, created_at ASC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var inputs []TaskInput
	for rows.Next() {
		var ti TaskInput
		var iterIdx sql.NullInt64
		var createdAtStr string
		if err := rows.Scan(&ti.ID, &ti.TaskID, &iterIdx, &ti.Objective, &createdAtStr); err != nil {
			return nil, err
		}
		ti.CreatedAt, _ = tsParse(createdAtStr)
		if iterIdx.Valid {
			idx := int(iterIdx.Int64)
			ti.IterationIndex = &idx
		}
		inputs = append(inputs, ti)
	}
	return inputs, nil
}

func (s *SQLiteMissionStore) SetSubtasks(taskID, sessionID string, iterationIndex *int, titles []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Delete existing subtasks for this task+session+iteration
	if iterationIndex != nil {
		tx.Exec(`DELETE FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index = ?`, taskID, sessionID, *iterationIndex)
	} else {
		tx.Exec(`DELETE FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index IS NULL`, taskID, sessionID)
	}

	now := tsNow()
	for i, title := range titles {
		status := "pending"
		if i == 0 {
			status = "in_progress"
		}
		id := generateID()
		if _, err := tx.Exec(
			`INSERT INTO mission_task_subtasks (id, task_id, session_id, iteration_index, idx, title, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, taskID, sessionID, iterationIndex, i, title, status, now,
		); err != nil {
			return fmt.Errorf("insert subtask %d: %w", i, err)
		}
	}

	return tx.Commit()
}

func (s *SQLiteMissionStore) GetSubtasks(taskID, sessionID string, iterationIndex *int) ([]Subtask, error) {
	var rows *sql.Rows
	var err error
	if iterationIndex != nil {
		rows, err = s.db.Query(
			`SELECT id, task_id, session_id, iteration_index, idx, title, status, created_at, completed_at FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index = ? ORDER BY idx`,
			taskID, sessionID, *iterationIndex,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT id, task_id, session_id, iteration_index, idx, title, status, created_at, completed_at FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index IS NULL ORDER BY idx`,
			taskID, sessionID,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanSubtasks(rows)
}

func (s *SQLiteMissionStore) GetSubtasksByTask(taskID string) ([]Subtask, error) {
	rows, err := s.db.Query(
		`SELECT id, task_id, session_id, iteration_index, idx, title, status, created_at, completed_at FROM mission_task_subtasks WHERE task_id = ? ORDER BY idx`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanSubtasks(rows)
}

func (s *SQLiteMissionStore) CompleteSubtask(taskID, sessionID string, iterationIndex *int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Find the first non-completed subtask
	var id string
	if iterationIndex != nil {
		err = tx.QueryRow(
			`SELECT id FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index = ? AND status IN ('pending', 'in_progress') ORDER BY idx LIMIT 1`,
			taskID, sessionID, *iterationIndex,
		).Scan(&id)
	} else {
		err = tx.QueryRow(
			`SELECT id FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index IS NULL AND status IN ('pending', 'in_progress') ORDER BY idx LIMIT 1`,
			taskID, sessionID,
		).Scan(&id)
	}
	if err != nil {
		return fmt.Errorf("no pending subtask to complete: %w", err)
	}

	// Mark it completed
	now := tsNow()
	if _, err := tx.Exec(`UPDATE mission_task_subtasks SET status = 'completed', completed_at = ? WHERE id = ?`, now, id); err != nil {
		return fmt.Errorf("complete subtask: %w", err)
	}

	// Advance next pending to in_progress
	if iterationIndex != nil {
		tx.Exec(
			`UPDATE mission_task_subtasks SET status = 'in_progress' WHERE id = (SELECT id FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index = ? AND status = 'pending' ORDER BY idx LIMIT 1)`,
			taskID, sessionID, *iterationIndex,
		)
	} else {
		tx.Exec(
			`UPDATE mission_task_subtasks SET status = 'in_progress' WHERE id = (SELECT id FROM mission_task_subtasks WHERE task_id = ? AND session_id = ? AND iteration_index IS NULL AND status = 'pending' ORDER BY idx LIMIT 1)`,
			taskID, sessionID,
		)
	}

	return tx.Commit()
}

func (s *SQLiteMissionStore) StoreRouteDecision(missionID, routerTask, targetTask, condition string) error {
	id := generateID()
	_, err := s.db.Exec(
		`INSERT INTO route_decisions (id, mission_id, router_task, target_task, condition_text, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, missionID, routerTask, targetTask, condition, tsNow(),
	)
	return err
}

func (s *SQLiteMissionStore) GetRouteDecisions(missionID string) ([]RouteDecision, error) {
	rows, err := s.db.Query(
		`SELECT id, mission_id, router_task, target_task, condition_text, created_at FROM route_decisions WHERE mission_id = ? ORDER BY created_at`,
		missionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var decisions []RouteDecision
	for rows.Next() {
		var d RouteDecision
		var createdAt string
		if err := rows.Scan(&d.ID, &d.MissionID, &d.RouterTask, &d.TargetTask, &d.ConditionText, &createdAt); err != nil {
			return nil, err
		}
		d.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
		decisions = append(decisions, d)
	}
	return decisions, rows.Err()
}

// =============================================================================
// SQLiteEventStore
// =============================================================================

type SQLiteEventStore struct {
	db *sql.DB
}

func (s *SQLiteEventStore) StoreEvent(event MissionEvent) error {
	_, err := s.db.Exec(
		`INSERT INTO mission_events (id, mission_id, task_id, session_id, iteration_index, event_type, data_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		event.ID, event.MissionID, event.TaskID, event.SessionID, event.IterationIndex, event.EventType, event.DataJSON, tsFrom(event.CreatedAt),
	)
	return err
}

func (s *SQLiteEventStore) StoreEvents(events []MissionEvent) error {
	if len(events) == 0 {
		return nil
	}
	const cols = 8
	args := make([]interface{}, 0, len(events)*cols)
	buf := make([]byte, 0, 256)
	buf = append(buf, "INSERT INTO mission_events (id, mission_id, task_id, session_id, iteration_index, event_type, data_json, created_at) VALUES "...)
	for i, e := range events {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, "(?,?,?,?,?,?,?,?)"...)
		args = append(args, e.ID, e.MissionID, e.TaskID, e.SessionID, e.IterationIndex, e.EventType, e.DataJSON, tsFrom(e.CreatedAt))
	}
	_, err := s.db.Exec(string(buf), args...)
	return err
}

func (s *SQLiteEventStore) GetEventsByMission(missionID string, limit, offset int) ([]MissionEvent, error) {
	rows, err := s.db.Query(
		`SELECT id, mission_id, task_id, session_id, iteration_index, event_type, data_json, created_at FROM mission_events WHERE mission_id = ? ORDER BY created_at ASC LIMIT ? OFFSET ?`,
		missionID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

func (s *SQLiteEventStore) GetEventsByTask(taskID string, limit, offset int) ([]MissionEvent, error) {
	rows, err := s.db.Query(
		`SELECT id, mission_id, task_id, session_id, iteration_index, event_type, data_json, created_at FROM mission_events WHERE task_id = ? ORDER BY created_at ASC LIMIT ? OFFSET ?`,
		taskID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}
