package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	commandcenter "squadron/internal/commandcenter"
	"squadron/internal/paths"
)

func ensureCommandCenterProfile() (commandcenter.Profile, error) {
	home, err := paths.SquadronHome()
	if err != nil {
		return commandcenter.Profile{}, fmt.Errorf("locate Squadron home: %w", err)
	}
	profile, err := commandcenter.Load(home)
	if err == nil {
		return profile, nil
	}
	if !errors.Is(err, commandcenter.ErrNotConfigured) {
		return commandcenter.Profile{}, err
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return commandcenter.Profile{}, fmt.Errorf("command center connection is not configured; run squadron engage from an interactive terminal once")
	}

	reader := bufio.NewReader(os.Stdin)
	fmt.Println("\nConnect this Squadron worker to Command Center.")
	fmt.Println("Enter the Command Center worker URL, then add this worker's pairing code in the workspace settings.")
	setup, err := promptRequired(reader, "Command Center WebSocket URL")
	if err != nil {
		return commandcenter.Profile{}, err
	}
	code, err := commandcenter.NewWorkerPairingCode()
	if err != nil {
		return commandcenter.Profile{}, err
	}
	fmt.Printf("\nPairing code (expires 10 minutes after adding it in Command Center):\n%s\n\n", code)
	fmt.Print("Add this code in Command Center, then press Enter to connect: ")
	if _, err := reader.ReadString('\n'); err != nil {
		return commandcenter.Profile{}, err
	}
	if strings.HasPrefix(setup, "ws://") {
		profile, err = commandcenter.EnrollLocal(context.Background(), home, setup, code)
	} else {
		profile, err = commandcenter.Enroll(context.Background(), home, setup, code)
	}
	if err != nil {
		return commandcenter.Profile{}, err
	}
	if err := commandcenter.Save(home, profile); err != nil {
		return commandcenter.Profile{}, err
	}
	if err := commandcenter.ClearPendingEnrollment(home); err != nil {
		return commandcenter.Profile{}, err
	}
	fmt.Printf("Saved the local Command Center connection in %s.\n", commandcenter.ProfilePath(home))
	return profile, nil
}

func promptRequired(reader *bufio.Reader, label string) (string, error) {
	fmt.Printf("%s: ", label)
	value, err := reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%s is required", strings.ToLower(label))
	}
	return value, nil
}
