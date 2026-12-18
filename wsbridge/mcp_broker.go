package wsbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"squadron/mcp"
	missionruntime "squadron/mission/runtime"
	"squadron/store"
)

// MCPBroker is available only when this worker has an enrolled Command Center
// credential. Local CLI runs continue using their own MCP configuration.
func (c *Client) MCPBroker() mcp.Broker {
	if c.workerIdentity == nil {
		return nil
	}
	return c
}

func (c *Client) ListTools(ctx context.Context, connection, runAs, grant string) ([]mcp.BrokerToolInfo, error) {
	var response struct {
		Tools []mcp.BrokerToolInfo `json:"tools"`
	}
	if err := c.mcpRequest(ctx, "tools", map[string]any{"connectionName": connection, "runAs": runAs, "executionGrant": grant}, &response); err != nil {
		return nil, err
	}
	return response.Tools, nil
}

func (c *Client) ResolveCall(ctx context.Context, connection, runAs, grant string) (mcp.BrokerAuthorization, error) {
	var response mcp.BrokerAuthorization
	if err := c.mcpRequest(ctx, "token", map[string]any{"connectionName": connection, "runAs": runAs, "executionGrant": grant}, &response); err != nil {
		return mcp.BrokerAuthorization{}, err
	}
	return response, nil
}

func (c *Client) CallStatic(ctx context.Context, connection, runAs, grant, toolName string, args map[string]any, toolUseID, idempotencyKey string) (mcp.BrokerResult, error) {
	var response mcp.BrokerResult
	if err := c.mcpRequest(ctx, "call", map[string]any{
		"connectionName": connection, "runAs": runAs, "executionGrant": grant, "toolName": toolName,
		"arguments": args, "toolUseId": toolUseID, "idempotencyKey": idempotencyKey,
	}, &response); err != nil {
		return mcp.BrokerResult{}, err
	}
	return response, nil
}

// releaseCompletedMissionMCPExecutionGrant runs only after the final mission
// in a routed chain has completed. Stopped and waiting runs retain their grant
// for durable resume.
func (c *Client) releaseCompletedMissionMCPExecutionGrant(grant string) {
	if grant == "" || c.workerIdentity == nil {
		return
	}
	if _, acknowledged := c.releasedMCPGrants.Load(grant); acknowledged {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var response struct {
		Released bool `json:"released"`
	}
	if err := c.mcpRequest(ctx, "release", map[string]string{"executionGrant": grant}, &response); err != nil {
		log.Printf("release completed mission connector grant: %v", err)
	} else {
		// The server also acknowledges grants already retired by a prior call.
		c.releasedMCPGrants.Store(grant, struct{}{})
	}
}

// ReconcileCompletedMissionMCPExecutionGrants retries releases that could not
// reach Command Center at completion time. The durable harness is the source
// of truth: a parent with a cross-mission launch must retain the shared grant
// until its final child finishes. This can run repeatedly after reconnects.
func (c *Client) ReconcileCompletedMissionMCPExecutionGrants() {
	if c.workerIdentity == nil || c.stores == nil {
		return
	}
	for offset := 0; ; offset += 100 {
		page, total, err := c.stores.Missions.ListMissions(100, offset)
		if err != nil {
			log.Printf("reconcile mission connector grants: list missions: %v", err)
			return
		}
		c.reconcileCompletedMissionMCPExecutionGrants(page)
		if offset+len(page) >= total || len(page) == 0 {
			return
		}
	}
}

func (c *Client) reconcileCompletedMissionMCPExecutionGrants(records []store.MissionRecord) {
	if c.workerIdentity == nil || c.stores == nil {
		return
	}
	for _, record := range records {
		if record.Status != "completed" {
			continue
		}
		harness, _, err := missionruntime.RestoreDurableHarness(c.stores.Runtime, record.ID)
		if err != nil || len(harness.Snapshot().CrossMissionLaunches) != 0 {
			continue
		}
		c.releaseCompletedMissionMCPExecutionGrant(harness.MCPExecutionGrant())
	}
}

func (c *Client) mcpRequest(ctx context.Context, operation string, payload any, target any) error {
	c.mu.Lock()
	commandCenterURL := c.commandCenterURL
	c.mu.Unlock()
	parsed, err := url.Parse(commandCenterURL)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("Command Center connection unavailable")
	}
	switch parsed.Scheme {
	case "ws":
		parsed.Scheme = "http"
	case "wss":
		parsed.Scheme = "https"
	default:
		return fmt.Errorf("invalid Command Center connection URL")
	}
	parsed.Path = "/internal/worker/mcp/" + operation
	parsed.RawQuery, parsed.Fragment = "", ""
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	if c.workerIdentity == nil || parsed.Scheme != "https" {
		return fmt.Errorf("secure Command Center worker identity required")
	}
	headers, err := c.workerIdentity.Headers(ctx, http.MethodPost, parsed.String())
	if err != nil {
		return err
	}
	request.Header = headers
	request.Header.Set("Content-Type", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("Command Center MCP request unavailable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		// Do not return the body: remote MCP errors may contain credentials.
		return fmt.Errorf("Command Center MCP %s returned HTTP %d", operation, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (3<<20)+1))
	if err != nil || len(data) > 3<<20 {
		return fmt.Errorf("Command Center MCP response exceeds size limit")
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("invalid Command Center MCP response")
	}
	return nil
}

var _ mcp.Broker = (*Client)(nil)
