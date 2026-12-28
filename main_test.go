//
// Copyright (c) 2026-present Douglas Hoard
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// TestMain makes the suite environment-agnostic: a developer running the tests
// from inside a tmux pane must get the same results as one running outside.
func TestMain(m *testing.M) {
	// Terminal tests re-run this test binary as tmgr itself.
	if os.Getenv("TMGR_TEST_RUN_MAIN") == "1" {
		os.Unsetenv("TMGR_TEST_RUN_MAIN")
		main()
		return
	}

	original, hadTMUX := os.LookupEnv("TMUX")
	os.Unsetenv("TMUX")
	code := m.Run()
	if hadTMUX {
		os.Setenv("TMUX", original)
	}
	os.Exit(code)
}

// setInsideTmux controls the environment that detectInsideTmux reads.
func setInsideTmux(t *testing.T, inside bool) {
	t.Helper()
	if inside {
		t.Setenv("TMUX", "/tmp/tmux-0/tmgr-test,1234,0")
		return
	}
	t.Setenv("TMUX", "")
}

func TestCompileSmoke(t *testing.T) {
	_ = model{}
	_ = Session{}
}

// pressKey sends a key message to the model and returns the updated model
func pressKey(m model, key string) tea.Model {
	var (
		updated tea.Model
		_       tea.Cmd
	)
	switch key {
	case "enter":
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	case "esc":
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	case "backspace":
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	default:
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	}
	return updated
}

// stubCreateFlow replaces the tmux-backed functions for the duration of a test
func stubCreateFlow(t *testing.T, createErr error, refreshed []Session, refreshErr error) {
	t.Helper()
	oldCreate, oldGet := createSessionFn, getSessionsFn
	// "$1" is the ID of the created session in the refreshed lists.
	createSessionFn = func(string) (string, error) { return "$1", createErr }
	getSessionsFn = func() ([]Session, error) { return refreshed, refreshErr }
	t.Cleanup(func() { createSessionFn, getSessionsFn = oldCreate, oldGet })
}

func TestCreateOpensInputMode(t *testing.T) {
	m := initialModel([]Session{{Name: "main", Windows: 1}})

	m2, ok := pressKey(m, "n").(model)
	if !ok {
		t.Fatal("expected model")
	}
	if !m2.creating {
		t.Error("expected creating mode after pressing n")
	}
	if got := m2.View(); !strings.Contains(got, "New session name:") {
		t.Errorf("view should contain input line, got: %q", got)
	}
	if got := m2.View(); !strings.Contains(got, "enter: create • esc: cancel") {
		t.Errorf("view should contain create help, got: %q", got)
	}
}

func TestCreateTypingAndBackspace(t *testing.T) {
	m := initialModel(nil)
	m.creating = true

	for _, k := range []string{"w", "o", "r", "k"} {
		m, _ = pressKey(m, k).(model)
	}
	if m.newSessionName != "work" {
		t.Errorf("expected name %q, got %q", "work", m.newSessionName)
	}

	m, _ = pressKey(m, "backspace").(model)
	if m.newSessionName != "wor" {
		t.Errorf("expected name %q after backspace, got %q", "wor", m.newSessionName)
	}
}

func TestCreateCancel(t *testing.T) {
	m := initialModel([]Session{{Name: "main"}})
	m, _ = pressKey(m, "n").(model)
	m, _ = pressKey(m, "x").(model)
	m2, ok := pressKey(m, "esc").(model)
	if !ok {
		t.Fatal("expected model")
	}
	if m2.creating || m2.newSessionName != "" {
		t.Errorf("expected create mode cleared, got creating=%v name=%q", m2.creating, m2.newSessionName)
	}
	if m2.quitting {
		t.Error("esc in create mode must cancel, not quit")
	}
}

func TestCreateEmptyNameIsNoop(t *testing.T) {
	called := false
	oldCreate := createSessionFn
	createSessionFn = func(string) (string, error) { called = true; return "", nil }
	t.Cleanup(func() { createSessionFn = oldCreate })

	m := initialModel(nil)
	m.creating = true
	m2, _ := pressKey(m, "enter").(model)

	if !m2.creating {
		t.Error("empty name + enter should stay in create mode")
	}
	if called {
		t.Error("empty name + enter must not invoke tmux")
	}
}

func TestCreateSuccessRefreshesAndSelects(t *testing.T) {
	stubCreateFlow(t, nil, []Session{{ID: "$0", Name: "aaa"}, {ID: "$1", Name: "work"}}, nil)

	m := initialModel([]Session{{Name: "aaa"}})
	m, _ = pressKey(m, "n").(model)
	for _, k := range []string{"w", "o", "r", "k"} {
		m, _ = pressKey(m, k).(model)
	}
	m2, ok := pressKey(m, "enter").(model)
	if !ok {
		t.Fatal("expected model")
	}

	if m2.creating || m2.newSessionName != "" {
		t.Error("expected create mode cleared after enter")
	}
	if m2.createErr != "" {
		t.Errorf("unexpected error: %q", m2.createErr)
	}
	if len(m2.sessions) != 2 || m2.sessions[1].Name != "work" {
		t.Errorf("expected refreshed list, got %+v", m2.sessions)
	}
	if m2.cursor != 1 {
		t.Errorf("expected cursor on new session (1), got %d", m2.cursor)
	}
}

func TestCreateFailureShowsInlineError(t *testing.T) {
	stubCreateFlow(t, errors.New("duplicate session: work"), nil, nil)

	m := initialModel([]Session{{Name: "main"}})
	m, _ = pressKey(m, "n").(model)
	for _, k := range []string{"w", "o", "r", "k"} {
		m, _ = pressKey(m, k).(model)
	}
	m2, _ := pressKey(m, "enter").(model)

	if m2.creating {
		t.Error("expected return to list mode on failure")
	}
	if m2.createErr == "" {
		t.Error("expected createErr to be set")
	}
	if got := m2.View(); !strings.Contains(got, "Error: duplicate session: work") {
		t.Errorf("view should show inline error, got: %q", got)
	}
	if len(m2.sessions) != 1 || m2.sessions[0].Name != "main" {
		t.Errorf("list must be unchanged on failure, got %+v", m2.sessions)
	}

	// Error clears when reopening create mode
	m3, _ := pressKey(m2, "n").(model)
	if m3.createErr != "" {
		t.Error("expected createErr cleared on n")
	}
}

func TestCreateSessionIntegration(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	name := fmt.Sprintf("tmgr-test-%d", time.Now().UnixNano())
	if _, err := createSession(name); err != nil {
		t.Skipf("tmux environment unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "kill-session", "-t", name).Run()
	})

	sessions, err := getSessions()
	if err != nil {
		t.Fatalf("getSessions: %v", err)
	}
	found := false
	for _, s := range sessions {
		if s.Name == name {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("created session %q not found in %v", name, sessions)
	}

	// Duplicate creation must fail so the UI error path is reachable
	if _, err := createSession(name); err == nil {
		t.Error("expected duplicate session creation to fail")
	}
}

func TestEmptyStateShowsDedicatedHelp(t *testing.T) {
	m := initialModel(nil)

	view := m.View()
	if !strings.Contains(view, "No tmux sessions found.") {
		t.Errorf("view should show the empty-state message, got: %q", view)
	}
	if !strings.Contains(view, "n: create • q/esc: quit") {
		t.Errorf("view should show empty-state help, got: %q", view)
	}
	if strings.Contains(view, "enter: attach") {
		t.Errorf("empty-state help must not advertise attach, got: %q", view)
	}
}

func TestEmptyStateHelpReplacedByCreateMode(t *testing.T) {
	m := initialModel(nil)
	m, _ = pressKey(m, "n").(model)

	view := m.View()
	if !strings.Contains(view, "enter: create • esc: cancel") {
		t.Errorf("create-mode help expected, got: %q", view)
	}
	if strings.Contains(view, "n: create • q/esc: quit") {
		t.Errorf("empty-state help must not render during create mode, got: %q", view)
	}
}

func TestNonEmptyStateHelpOutsideTmux(t *testing.T) {
	setInsideTmux(t, false)
	m := initialModel([]Session{{Name: "main", Windows: 1}})

	view := m.View()
	if !strings.Contains(view, "enter: attach") {
		t.Errorf("generic help expected for non-empty list, got: %q", view)
	}
	if strings.Contains(view, "enter: switch") {
		t.Errorf("help must not advertise switching outside tmux, got: %q", view)
	}
	if strings.Contains(view, "No tmux sessions found.") {
		t.Errorf("empty-state message must not render with sessions, got: %q", view)
	}
}

func TestNonEmptyStateHelpInsideTmux(t *testing.T) {
	setInsideTmux(t, true)
	m := initialModel([]Session{{Name: "main", Windows: 1}})

	view := m.View()
	if !strings.Contains(view, "enter: switch") {
		t.Errorf("help should advertise switch when inside tmux, got: %q", view)
	}
	if strings.Contains(view, "enter: attach") {
		t.Errorf("help must not advertise attach when inside tmux, got: %q", view)
	}
}

func TestEmptyStateHelpInsideTmuxDoesNotAdvertiseActivation(t *testing.T) {
	setInsideTmux(t, true)
	m := initialModel(nil)

	view := m.View()
	if !strings.Contains(view, "n: create • q/esc: quit") {
		t.Errorf("empty-state help expected, got: %q", view)
	}
	if strings.Contains(view, "enter:") {
		t.Errorf("empty-state help must not advertise activation, got: %q", view)
	}
}

// otherModel is a tea.Model that is not the app's model, used to exercise
// attachSelected's defensive type-assertion guard.
type otherModel struct{}

func (otherModel) Init() tea.Cmd                       { return nil }
func (otherModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return nil, nil }
func (otherModel) View() string                        { return "" }

func TestDetectInsideTmux(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-0/tmgr-test,1234,0")
	if !detectInsideTmux() {
		t.Error("expected inside-tmux detection when TMUX is set")
	}

	t.Setenv("TMUX", "")
	if detectInsideTmux() {
		t.Error("expected outside-tmux detection when TMUX is empty")
	}
}

func TestSwitchClientMissingTmuxReturnsError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := switchClient(Session{Name: "does-not-matter"})
	if err == nil {
		t.Fatal("expected error when tmux is not on PATH")
	}
	if !strings.Contains(err.Error(), "tmux not found") {
		t.Errorf("expected 'tmux not found' in error, got: %v", err)
	}
}

func TestSwitchClientNoCurrentClientIntegration(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	server := fmt.Sprintf("tmgr-it-%d", time.Now().UnixNano())
	private := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", server}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	if _, err := private("new-session", "-d", "-s", "keep"); err != nil {
		t.Skipf("tmux environment unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", server, "kill-server").Run()
	})

	socketPath, err := private("display-message", "-p", "-t", "keep", "#{socket_path}")
	if err != nil || socketPath == "" {
		t.Skipf("cannot determine private socket path for %q: %v", server, err)
	}
	serverPID, err := private("display-message", "-p", "-t", "keep", "#{pid}")
	if err != nil || serverPID == "" {
		t.Skipf("cannot determine private server pid for %q: %v", server, err)
	}
	sessionID, err := private("display-message", "-p", "-t", "keep", "#{session_id}")
	if err != nil || sessionID == "" {
		t.Skipf("cannot determine session id for %q: %v", server, err)
	}

	// Point tmux at the private server that has no attached client, so the real
	// switch-client command runs and its stderr is captured without a pty.
	t.Setenv("TMUX", fmt.Sprintf("%s,%s,%s", socketPath, serverPID, strings.TrimPrefix(sessionID, "$")))

	err = switchClient(Session{ID: sessionID, Name: "keep"})
	if err == nil {
		t.Fatal("expected switch to fail without an attached client")
	}
	if !strings.Contains(err.Error(), "current client") {
		t.Errorf("expected 'current client' in error, got: %v", err)
	}
}

func TestAttachSessionMissingTmuxReturnsError(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // ensure tmux is not resolvable
	err := attachSession(Session{Name: "does-not-matter"})
	if err == nil {
		t.Fatal("expected error when tmux is not on PATH")
	}
	if !strings.Contains(err.Error(), "tmux not found") {
		t.Errorf("expected 'tmux not found' in error, got: %v", err)
	}
}

// stubActivation replaces both activation actions and records the IDs of the
// sessions each was used for.
func stubActivation(t *testing.T, attachErr, switchErr error) (attached, switched *[]string) {
	t.Helper()
	oldAttach, oldSwitch := attachSessionFn, switchClientFn
	attachIDs := []string{}
	switchIDs := []string{}
	attachSessionFn = func(session Session) error {
		attachIDs = append(attachIDs, session.ID)
		return attachErr
	}
	switchClientFn = func(session Session) error {
		switchIDs = append(switchIDs, session.ID)
		return switchErr
	}
	t.Cleanup(func() { attachSessionFn, switchClientFn = oldAttach, oldSwitch })
	return &attachIDs, &switchIDs
}

func TestActivateSelectedNoSelection(t *testing.T) {
	attached, switched := stubActivation(t, nil, nil)

	m := initialModel([]Session{{Name: "main"}})
	if err := activateSelected(m); err != nil {
		t.Fatalf("expected nil for no selection, got: %v", err)
	}
	if len(*attached) != 0 || len(*switched) != 0 {
		t.Errorf("no activation expected without a selection, got attach=%v switch=%v", *attached, *switched)
	}
}

func TestActivateSelectedNonModelReturnsNil(t *testing.T) {
	setInsideTmux(t, true)
	attached, switched := stubActivation(t, nil, nil)

	if err := activateSelected(otherModel{}); err != nil {
		t.Fatalf("expected nil for non-model, got: %v", err)
	}
	if len(*attached) != 0 || len(*switched) != 0 {
		t.Errorf("no activation expected for a non-model, got attach=%v switch=%v", *attached, *switched)
	}
}

func TestActivateSelectedOutsideCallsAttach(t *testing.T) {
	setInsideTmux(t, false)
	sentinel := errors.New("boom")
	attached, switched := stubActivation(t, sentinel, nil)

	m := initialModel([]Session{{ID: "$7", Name: "dev"}})
	m.selected = &m.sessions[0]

	if err := activateSelected(m); err != sentinel {
		t.Fatalf("expected sentinel error, got: %v", err)
	}
	if len(*attached) != 1 || (*attached)[0] != "$7" {
		t.Errorf("expected attach for %q, got %v", "$7", *attached)
	}
	if len(*switched) != 0 {
		t.Errorf("switch must not be called outside tmux, got %v", *switched)
	}
}

func TestActivateSelectedInsideCallsSwitch(t *testing.T) {
	setInsideTmux(t, true)
	attached, switched := stubActivation(t, nil, nil)

	m := initialModel([]Session{{ID: "$7", Name: "dev"}})
	m.selected = &m.sessions[0]

	if err := activateSelected(m); err != nil {
		t.Fatalf("expected nil, got: %v", err)
	}
	if len(*switched) != 1 || (*switched)[0] != "$7" {
		t.Errorf("expected switch to %q, got %v", "$7", *switched)
	}
	if len(*attached) != 0 {
		t.Errorf("attach must never be called inside tmux (nested session), got %v", *attached)
	}
}

func TestActivateSelectedInsideSwitchErrorPropagates(t *testing.T) {
	setInsideTmux(t, true)
	sentinel := errors.New("no current client")
	attached, switched := stubActivation(t, nil, sentinel)

	m := initialModel([]Session{{ID: "$7", Name: "dev"}})
	m.selected = &m.sessions[0]

	if err := activateSelected(m); err != sentinel {
		t.Fatalf("expected switch error to propagate, got: %v", err)
	}
	if len(*switched) != 1 {
		t.Errorf("expected one switch attempt, got %v", *switched)
	}
	if len(*attached) != 0 {
		t.Errorf("attach must not be attempted after a switch failure, got %v", *attached)
	}
}

func TestFindSession(t *testing.T) {
	sessions := []Session{{Name: "dev"}, {Name: "main"}}

	if s, ok := findSession(sessions, "main"); !ok || s.Name != "main" {
		t.Errorf("expected to find main, got %+v ok=%v", s, ok)
	}
	if _, ok := findSession(sessions, "missing"); ok {
		t.Error("expected missing session not to be found")
	}
	if _, ok := findSession(sessions, "ma"); ok {
		t.Error("expected exact-name match only")
	}
}

func TestFormatSessionListAlphabetical(t *testing.T) {
	sessions := []Session{{Name: "zeta"}, {Name: "alpha"}, {Name: "mid"}}
	want := "alpha\nmid\nzeta\n"
	if got := formatSessionList(sessions); got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestFormatSessionListEmpty(t *testing.T) {
	want := "No tmux sessions found.\n"
	if got := formatSessionList(nil); got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestActivateSessionOutsideCallsAttach(t *testing.T) {
	setInsideTmux(t, false)
	sentinel := errors.New("boom")
	attached, switched := stubActivation(t, sentinel, nil)

	if err := activateSession(Session{ID: "$7", Name: "dev"}); err != sentinel {
		t.Fatalf("expected sentinel error, got: %v", err)
	}
	if len(*attached) != 1 || (*attached)[0] != "$7" {
		t.Errorf("expected attach for %q, got %v", "$7", *attached)
	}
	if len(*switched) != 0 {
		t.Errorf("switch must not be called outside tmux, got %v", *switched)
	}
}

func TestActivateSessionInsideCallsSwitch(t *testing.T) {
	setInsideTmux(t, true)
	attached, switched := stubActivation(t, nil, nil)

	if err := activateSession(Session{ID: "$7", Name: "dev"}); err != nil {
		t.Fatalf("expected nil, got: %v", err)
	}
	if len(*switched) != 1 || (*switched)[0] != "$7" {
		t.Errorf("expected switch to %q, got %v", "$7", *switched)
	}
	if len(*attached) != 0 {
		t.Errorf("attach must not be called inside tmux, got %v", *attached)
	}
}

// stubRenameFlow replaces the tmux-backed functions for the duration of a
// rename test and records the rename requests made.
func stubRenameFlow(t *testing.T, renameErr error, refreshed []Session, refreshErr error) *[]string {
	t.Helper()
	oldRename, oldGet := renameSessionFn, getSessionsFn
	var calls []string
	renameSessionFn = func(session Session, newName string) error {
		calls = append(calls, session.ID+"->"+newName)
		return renameErr
	}
	getSessionsFn = func() ([]Session, error) { return refreshed, refreshErr }
	t.Cleanup(func() { renameSessionFn, getSessionsFn = oldRename, oldGet })
	return &calls
}

func TestRenamePrefillsExistingName(t *testing.T) {
	m := initialModel([]Session{{ID: "$0", Name: "alpha"}, {ID: "$1", Name: "beta"}})
	m.cursor = 1

	m2, ok := pressKey(m, "r").(model)
	if !ok {
		t.Fatal("expected model")
	}
	if !m2.renaming {
		t.Error("expected renaming mode after pressing r")
	}
	if m2.newName != "beta" {
		t.Errorf("expected rename input pre-filled with %q, got %q", "beta", m2.newName)
	}
	if got := m2.View(); !strings.Contains(got, "Rename session to: beta") {
		t.Errorf("view should show pre-filled name, got: %q", got)
	}
}

func TestRenameEditingPrefilledName(t *testing.T) {
	m := initialModel([]Session{{Name: "beta"}})
	m, _ = pressKey(m, "r").(model)

	m, _ = pressKey(m, "backspace").(model)
	if m.newName != "bet" {
		t.Errorf("expected %q after backspace, got %q", "bet", m.newName)
	}
	m, _ = pressKey(m, "x").(model)
	if m.newName != "betx" {
		t.Errorf("expected %q after typing, got %q", "betx", m.newName)
	}
}

func TestRenameBackspaceRemovesWholeRune(t *testing.T) {
	m := initialModel([]Session{{Name: "café"}})
	m, _ = pressKey(m, "r").(model)
	m, _ = pressKey(m, "backspace").(model)
	if m.newName != "caf" {
		t.Errorf("expected multi-byte rune removed intact, got %q", m.newName)
	}
	m, _ = pressKey(m, "é").(model)
	if m.newName != "café" {
		t.Errorf("expected typed multi-byte rune appended, got %q", m.newName)
	}
}

func TestRenameCancelLeavesSessionsUnchanged(t *testing.T) {
	calls := stubRenameFlow(t, nil, nil, nil)

	m := initialModel([]Session{{Name: "alpha"}})
	m, _ = pressKey(m, "r").(model)
	m, _ = pressKey(m, "z").(model)
	m2, _ := pressKey(m, "esc").(model)

	if m2.renaming || m2.newName != "" {
		t.Errorf("expected rename mode cleared, got renaming=%v name=%q", m2.renaming, m2.newName)
	}
	if m2.quitting {
		t.Error("esc in rename mode must cancel, not quit")
	}
	if len(*calls) != 0 {
		t.Errorf("cancel must not invoke tmux, got %v", *calls)
	}
	if m2.sessions[0].Name != "alpha" {
		t.Errorf("sessions must be unchanged, got %+v", m2.sessions)
	}
}

func TestRenameUnchangedNameIsNoop(t *testing.T) {
	calls := stubRenameFlow(t, nil, nil, nil)

	m := initialModel([]Session{{Name: "alpha"}})
	m, _ = pressKey(m, "r").(model)
	m2, _ := pressKey(m, "enter").(model)

	if len(*calls) != 0 {
		t.Errorf("unchanged name must not invoke tmux, got %v", *calls)
	}
	if m2.renaming || m2.newName != "" {
		t.Errorf("expected rename mode cleared, got renaming=%v name=%q", m2.renaming, m2.newName)
	}
	if m2.createErr != "" {
		t.Errorf("unexpected error: %q", m2.createErr)
	}
}

func TestRenameSuccessRefreshesAndSelects(t *testing.T) {
	calls := stubRenameFlow(t, nil, []Session{{ID: "$0", Name: "alpha"}, {ID: "$1", Name: "gamma"}}, nil)

	m := initialModel([]Session{{ID: "$0", Name: "alpha"}, {ID: "$1", Name: "beta"}})
	m.cursor = 1
	m, _ = pressKey(m, "r").(model)
	for i := 0; i < 4; i++ {
		m, _ = pressKey(m, "backspace").(model)
	}
	for _, k := range []string{"g", "a", "m", "m", "a"} {
		m, _ = pressKey(m, k).(model)
	}
	m2, _ := pressKey(m, "enter").(model)

	if len(*calls) != 1 || (*calls)[0] != "$1->gamma" {
		t.Fatalf("expected rename $1->gamma, got %v", *calls)
	}
	if m2.renaming || m2.newName != "" {
		t.Errorf("expected rename mode cleared, got renaming=%v name=%q", m2.renaming, m2.newName)
	}
	if m2.createErr != "" {
		t.Errorf("unexpected error: %q", m2.createErr)
	}
	if len(m2.sessions) != 2 || m2.sessions[1].Name != "gamma" {
		t.Errorf("expected refreshed list, got %+v", m2.sessions)
	}
	if m2.cursor != 1 {
		t.Errorf("expected cursor on renamed session (1), got %d", m2.cursor)
	}
}

func TestRenameNormalizedTargetMovesCursor(t *testing.T) {
	calls := stubRenameFlow(t, nil, []Session{{ID: "$1", Name: "a0"}, {ID: "$0", Name: "a_b"}}, nil)

	m := initialModel([]Session{{ID: "$0", Name: "alpha"}, {ID: "$1", Name: "beta"}})
	m.cursor = 0
	m, _ = pressKey(m, "r").(model)
	m.newName = "a:b"
	m2, _ := pressKey(m, "enter").(model)

	if len(*calls) != 1 || (*calls)[0] != "$0->a:b" {
		t.Fatalf("expected rename $0->a:b, got %v", *calls)
	}
	if m2.cursor != 1 {
		t.Errorf("expected cursor on tmux-normalized name a_b (1), got %d", m2.cursor)
	}
}

func TestRenameFailureShowsInlineError(t *testing.T) {
	calls := stubRenameFlow(t, errors.New("duplicate session: alpha: exit status 1"), nil, nil)

	m := initialModel([]Session{{ID: "$0", Name: "alpha"}, {ID: "$1", Name: "beta"}})
	m.cursor = 1
	m, _ = pressKey(m, "r").(model)
	m.newName = "alpha"
	m2, _ := pressKey(m, "enter").(model)

	if len(*calls) != 1 || (*calls)[0] != "$1->alpha" {
		t.Fatalf("expected rename $1->alpha, got %v", *calls)
	}
	if m2.renaming {
		t.Error("expected return to list mode on failure")
	}
	if m2.createErr == "" {
		t.Error("expected createErr to be set")
	}
	if got := m2.View(); !strings.Contains(got, "Error: duplicate session: alpha") {
		t.Errorf("view should show inline error, got: %q", got)
	}
	if len(m2.sessions) != 2 || m2.sessions[1].Name != "beta" {
		t.Errorf("list must be unchanged on failure, got %+v", m2.sessions)
	}

	// Error clears when reopening rename mode, and the input is pre-filled.
	m3, _ := pressKey(m2, "r").(model)
	if m3.createErr != "" {
		t.Error("expected createErr cleared on r")
	}
	if m3.newName != "beta" {
		t.Errorf("expected rename input pre-filled with %q, got %q", "beta", m3.newName)
	}
}

func TestRenameSessionIntegration(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	oldName := "tmgr-test-" + suffix
	newName := "tmgr-test-renamed-" + suffix
	otherName := "tmgr-test-other-" + suffix
	id, err := createSession(oldName)
	if err != nil {
		t.Skipf("tmux environment unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "kill-session", "-t", newName).Run()
		_ = exec.Command("tmux", "kill-session", "-t", oldName).Run()
	})
	if _, err := createSession(otherName); err != nil {
		t.Skipf("tmux environment unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "kill-session", "-t", otherName).Run()
	})

	if err := renameSession(Session{ID: id, Name: oldName}, newName); err != nil {
		t.Fatalf("renameSession: %v", err)
	}
	sessions, err := getSessions()
	if err != nil {
		t.Fatalf("getSessions: %v", err)
	}
	if _, ok := findSession(sessions, newName); !ok {
		t.Errorf("renamed session %q not found in %v", newName, sessions)
	}
	if _, ok := findSession(sessions, oldName); ok {
		t.Errorf("old session name %q still present in %v", oldName, sessions)
	}

	// Renaming onto an existing session name must fail so the UI error path
	// is reachable.
	if err := renameSession(Session{ID: id, Name: newName}, otherName); err == nil {
		t.Error("expected duplicate session rename to fail")
	} else if !strings.Contains(err.Error(), "duplicate session") {
		t.Errorf("expected 'duplicate session' in error, got: %v", err)
	}
}

// stubGetSessions replaces the session lookup and records how often it ran.
func stubGetSessions(t *testing.T, sessions []Session, err error) *int {
	t.Helper()
	old := getSessionsFn
	calls := 0
	getSessionsFn = func() ([]Session, error) {
		calls++
		return sessions, err
	}
	t.Cleanup(func() { getSessionsFn = old })
	return &calls
}

// createdID is the ID stubCreateSession reports for a created session.
const createdID = "$9"

// stubCreateSession replaces session creation and records the requested names.
func stubCreateSession(t *testing.T, createErr error) *[]string {
	t.Helper()
	old := createSessionFn
	var names []string
	createSessionFn = func(name string) (string, error) {
		names = append(names, name)
		if createErr != nil {
			return "", createErr
		}
		return createdID, nil
	}
	t.Cleanup(func() { createSessionFn = old })
	return &names
}

// runCLI runs the command line with captured output streams.
func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    cliArgs
		wantErr bool
	}{
		{name: "no arguments opens TUI", args: nil, want: cliArgs{action: actionTUI}},
		{name: "help", args: []string{"--help"}, want: cliArgs{action: actionHelp}},
		{name: "list", args: []string{"--list"}, want: cliArgs{action: actionList}},
		{name: "version", args: []string{"--version"}, want: cliArgs{action: actionVersion}},
		{name: "session name attaches", args: []string{"dev"}, want: cliArgs{action: actionAttach, session: "dev"}},
		{name: "attach option with name", args: []string{"--attach", "dev"}, want: cliArgs{action: actionAttachOrCreate, session: "dev"}},
		{name: "attach option with equals name", args: []string{"--attach=dev"}, want: cliArgs{action: actionAttachOrCreate, session: "dev"}},
		{name: "attach option without name", args: []string{"--attach"}, wantErr: true},
		{name: "attach option with empty equals name", args: []string{"--attach="}, wantErr: true},
		{name: "attach option with empty name", args: []string{"--attach", ""}, wantErr: true},
		{name: "attach option with leading dash name", args: []string{"--attach", "-v"}, wantErr: true},
		{name: "attach option with option as name", args: []string{"--attach", "--help"}, wantErr: true},
		{name: "attach option with extra argument", args: []string{"--attach", "dev", "extra"}, wantErr: true},
		{name: "attach equals option with extra argument", args: []string{"--attach=dev", "extra"}, wantErr: true},
		{name: "short version option is rejected", args: []string{"-v"}, wantErr: true},
		{name: "short help option is rejected", args: []string{"-h"}, wantErr: true},
		{name: "short list option is rejected", args: []string{"-l"}, wantErr: true},
		{name: "unknown long option is rejected", args: []string{"--bogus"}, wantErr: true},
		{name: "end of options marker is rejected", args: []string{"--"}, wantErr: true},
		{name: "two session names are rejected", args: []string{"a", "b"}, wantErr: true},
		{name: "extra argument after help is rejected", args: []string{"--help", "x"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("expected %+v, got %+v", tt.want, got)
			}
		})
	}
}

func TestRunHelp(t *testing.T) {
	calls := stubGetSessions(t, nil, errors.New("session lookup must not run for --help"))

	code, stdout, stderr := runCLI(t, "--help")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
	for _, want := range []string{
		"Usage:",
		"tmgr [options] [session-name]",
		"Arguments:",
		"session-name",
		"Options:",
		"  --attach <name>",
		"  --help",
		"  --list",
		"  --version",
		"Examples:",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help should contain %q, got:\n%s", want, stdout)
		}
	}
	if !strings.HasSuffix(stdout, "\n") {
		t.Errorf("help should end with a newline, got %q", stdout)
	}
	if *calls != 0 {
		t.Errorf("--help must not look up sessions, got %d calls", *calls)
	}
}

func TestRunVersion(t *testing.T) {
	calls := stubGetSessions(t, nil, errors.New("session lookup must not run for --version"))
	oldVersion := version
	version = "test-version"
	t.Cleanup(func() { version = oldVersion })

	code, stdout, stderr := runCLI(t, "--version")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if want := "tmgr test-version\n"; stdout != want {
		t.Errorf("expected %q, got %q", want, stdout)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
	if *calls != 0 {
		t.Errorf("--version must not look up sessions, got %d calls", *calls)
	}
}

func TestRunList(t *testing.T) {
	stubGetSessions(t, []Session{{Name: "zeta"}, {Name: "alpha"}}, nil)

	code, stdout, stderr := runCLI(t, "--list")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if want := "alpha\nzeta\n"; stdout != want {
		t.Errorf("expected %q, got %q", want, stdout)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
}

func TestRunListEmpty(t *testing.T) {
	stubGetSessions(t, nil, nil)

	code, stdout, stderr := runCLI(t, "--list")
	if code != 0 {
		t.Errorf("expected exit 0 for an empty listing, got %d", code)
	}
	if want := "No tmux sessions found.\n"; stdout != want {
		t.Errorf("expected %q, got %q", want, stdout)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
}

func TestRunListGetSessionsError(t *testing.T) {
	stubGetSessions(t, nil, errors.New("tmux not found"))

	code, stdout, stderr := runCLI(t, "--list")
	if code != 1 {
		t.Errorf("expected exit 1, got %d", code)
	}
	if !strings.Contains(stdout, "Error:") || !strings.Contains(stdout, "tmux not found") {
		t.Errorf("expected error message on stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
}

func TestRunShortOptionsRejected(t *testing.T) {
	for _, opt := range []string{"-v", "-h", "-l", "--bogus"} {
		t.Run(opt, func(t *testing.T) {
			calls := stubGetSessions(t, []Session{{Name: "dev"}}, nil)

			code, stdout, stderr := runCLI(t, opt)
			if code != 2 {
				t.Errorf("expected exit 2, got %d", code)
			}
			if stdout != "" {
				t.Errorf("expected empty stdout, got %q", stdout)
			}
			want := fmt.Sprintf("unknown option %q", opt)
			if !strings.Contains(stderr, want) {
				t.Errorf("expected stderr to contain %q, got %q", want, stderr)
			}
			if !strings.Contains(stderr, usageLine) {
				t.Errorf("expected stderr to contain usage %q, got %q", usageLine, stderr)
			}
			if *calls != 0 {
				t.Errorf("unknown option must not look up sessions, got %d calls", *calls)
			}
		})
	}
}

func TestRunTooManyArgs(t *testing.T) {
	for _, args := range [][]string{{"a", "b"}, {"--help", "x"}, {"--list", "--version"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			calls := stubGetSessions(t, nil, nil)

			code, stdout, stderr := runCLI(t, args...)
			if code != 2 {
				t.Errorf("expected exit 2, got %d", code)
			}
			if stdout != "" {
				t.Errorf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "too many arguments") || !strings.Contains(stderr, usageLine) {
				t.Errorf("expected usage error on stderr, got %q", stderr)
			}
			if *calls != 0 {
				t.Errorf("usage error must not look up sessions, got %d calls", *calls)
			}
		})
	}
}

func TestRunAttach(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, []Session{{ID: "$7", Name: "dev"}}, nil)
	attached, switched := stubActivation(t, nil, nil)

	code, stdout, stderr := runCLI(t, "dev")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("expected no output, got stdout=%q stderr=%q", stdout, stderr)
	}
	if len(*attached) != 1 || (*attached)[0] != "$7" {
		t.Errorf("expected attach for $7, got %v", *attached)
	}
	if len(*switched) != 0 {
		t.Errorf("switch must not be called outside tmux, got %v", *switched)
	}
}

func TestRunAttachInsideTmuxSwitches(t *testing.T) {
	setInsideTmux(t, true)
	stubGetSessions(t, []Session{{ID: "$7", Name: "dev"}}, nil)
	attached, switched := stubActivation(t, nil, nil)

	code, _, _ := runCLI(t, "dev")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if len(*switched) != 1 || (*switched)[0] != "$7" {
		t.Errorf("expected switch to $7, got %v", *switched)
	}
	if len(*attached) != 0 {
		t.Errorf("attach must not be called inside tmux, got %v", *attached)
	}
}

func TestRunAttachMissingSession(t *testing.T) {
	stubGetSessions(t, []Session{{Name: "dev"}}, nil)
	attached, switched := stubActivation(t, nil, nil)

	code, stdout, stderr := runCLI(t, "missing")
	if code != 1 {
		t.Errorf("expected exit 1, got %d", code)
	}
	if stdout != "dev\n" {
		t.Errorf("expected the session list, got %q", stdout)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
	if len(*attached) != 0 || len(*switched) != 0 {
		t.Errorf("missing session must not be activated: attach=%v switch=%v", *attached, *switched)
	}
}

func TestRunAttachError(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, []Session{{Name: "dev"}}, nil)
	stubActivation(t, errors.New("attach failed"), nil)

	code, stdout, _ := runCLI(t, "dev")
	if code != 1 {
		t.Errorf("expected exit 1, got %d", code)
	}
	if !strings.Contains(stdout, "Error:") || !strings.Contains(stdout, "attach failed") {
		t.Errorf("expected error message on stdout, got %q", stdout)
	}
}

func TestRunAttachOrCreateExisting(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, []Session{{ID: "$7", Name: "dev"}}, nil)
	created := stubCreateSession(t, errors.New("create must not be called"))
	attached, switched := stubActivation(t, nil, nil)

	code, stdout, stderr := runCLI(t, "--attach", "dev")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("expected no output, got stdout=%q stderr=%q", stdout, stderr)
	}
	if len(*created) != 0 {
		t.Errorf("existing session must not be created, got %v", *created)
	}
	if len(*attached) != 1 || (*attached)[0] != "$7" {
		t.Errorf("expected attach for $7, got %v", *attached)
	}
	if len(*switched) != 0 {
		t.Errorf("switch must not be called outside tmux, got %v", *switched)
	}
}

func TestRunAttachOrCreateExistingInsideTmux(t *testing.T) {
	setInsideTmux(t, true)
	stubGetSessions(t, []Session{{ID: "$7", Name: "dev"}}, nil)
	created := stubCreateSession(t, errors.New("create must not be called"))
	attached, switched := stubActivation(t, nil, nil)

	code, _, _ := runCLI(t, "--attach=dev")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if len(*created) != 0 {
		t.Errorf("existing session must not be created, got %v", *created)
	}
	if len(*switched) != 1 || (*switched)[0] != "$7" {
		t.Errorf("expected switch to $7, got %v", *switched)
	}
	if len(*attached) != 0 {
		t.Errorf("attach must not be called inside tmux, got %v", *attached)
	}
}

func TestRunAttachOrCreateCreates(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, nil, nil)
	created := stubCreateSession(t, nil)
	attached, _ := stubActivation(t, nil, nil)

	code, stdout, stderr := runCLI(t, "--attach", "dev")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("expected no output, got stdout=%q stderr=%q", stdout, stderr)
	}
	if len(*created) != 1 || (*created)[0] != "dev" {
		t.Errorf("expected create for dev, got %v", *created)
	}
	if len(*attached) != 1 || (*attached)[0] != createdID {
		t.Errorf("expected attach for %s, got %v", createdID, *attached)
	}
}

func TestRunAttachOrCreateCreatesAndSwitchesInsideTmux(t *testing.T) {
	setInsideTmux(t, true)
	stubGetSessions(t, nil, nil)
	created := stubCreateSession(t, nil)
	_, switched := stubActivation(t, nil, nil)

	code, _, _ := runCLI(t, "--attach", "dev")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if len(*created) != 1 || (*created)[0] != "dev" {
		t.Errorf("expected create for dev, got %v", *created)
	}
	if len(*switched) != 1 || (*switched)[0] != createdID {
		t.Errorf("expected switch to %s, got %v", createdID, *switched)
	}
}

// The name goes to tmux unchanged; the returned ID is what gets activated.
func TestRunAttachOrCreatePassesNameUnchanged(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, []Session{{ID: "$3", Name: "a_b_c"}}, nil)
	created := stubCreateSession(t, nil)
	attached, _ := stubActivation(t, nil, nil)

	code, _, _ := runCLI(t, "--attach", "a.b:c")
	if code != 0 {
		t.Errorf("expected exit 0, got %d", code)
	}
	if len(*created) != 1 || (*created)[0] != "a.b:c" {
		t.Errorf("expected create for a.b:c, got %v", *created)
	}
	if len(*attached) != 1 || (*attached)[0] != createdID {
		t.Errorf("expected attach for %s, got %v", createdID, *attached)
	}
}

// Older tmux versions store "a.b:c" as "a_b_c" and report it as a duplicate.
func TestRunAttachOrCreateExistingUnderStoredName(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, []Session{{ID: "$3", Name: "a_b_c"}}, nil)
	stubCreateSession(t, errors.New("duplicate session: a_b_c"))
	attached, _ := stubActivation(t, nil, nil)

	code, stdout, _ := runCLI(t, "--attach", "a.b:c")
	if code != 0 {
		t.Errorf("expected exit 0, got %d (%q)", code, stdout)
	}
	if len(*attached) != 1 || (*attached)[0] != "$3" {
		t.Errorf("expected attach for $3, got %v", *attached)
	}
}

// A failure other than a duplicate must not reach a similarly named session.
func TestRunAttachOrCreateOtherErrorIgnoresSimilarName(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, []Session{{ID: "$3", Name: "a_b"}}, nil)
	stubCreateSession(t, errors.New("create failed"))
	attached, _ := stubActivation(t, nil, nil)

	code, stdout, _ := runCLI(t, "--attach", "a.b")
	if code != 1 || !strings.Contains(stdout, "create failed") {
		t.Errorf("expected exit 1 with the create error, got %d %q", code, stdout)
	}
	if len(*attached) != 0 {
		t.Errorf("no session must be activated, got %v", *attached)
	}
}

func TestRunAttachOrCreateCreateError(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, nil, nil)
	stubCreateSession(t, errors.New("create failed"))
	attached, switched := stubActivation(t, nil, nil)

	code, stdout, stderr := runCLI(t, "--attach", "dev")
	if code != 1 {
		t.Errorf("expected exit 1, got %d", code)
	}
	if !strings.Contains(stdout, "Error:") || !strings.Contains(stdout, "create failed") {
		t.Errorf("expected error message on stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
	if len(*attached) != 0 || len(*switched) != 0 {
		t.Errorf("session must not be activated after create failure: attach=%v switch=%v", *attached, *switched)
	}
}

func TestRunAttachOrCreateRace(t *testing.T) {
	setInsideTmux(t, false)
	oldGet := getSessionsFn
	calls := 0
	getSessionsFn = func() ([]Session, error) {
		calls++
		if calls == 1 {
			return nil, nil
		}
		return []Session{{ID: "$7", Name: "dev"}}, nil
	}
	t.Cleanup(func() { getSessionsFn = oldGet })
	stubCreateSession(t, errors.New("duplicate session: dev"))
	attached, _ := stubActivation(t, nil, nil)

	code, stdout, stderr := runCLI(t, "--attach", "dev")
	if code != 0 {
		t.Errorf("expected exit 0 when the session exists on re-list, got %d", code)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("expected no output, got stdout=%q stderr=%q", stdout, stderr)
	}
	if calls != 2 {
		t.Errorf("expected a second session lookup after create failure, got %d calls", calls)
	}
	if len(*attached) != 1 || (*attached)[0] != "$7" {
		t.Errorf("expected attach for $7, got %v", *attached)
	}
}

func TestRunAttachOrCreateActivationError(t *testing.T) {
	setInsideTmux(t, false)
	stubGetSessions(t, nil, nil)
	created := stubCreateSession(t, nil)
	stubActivation(t, errors.New("attach failed"), nil)

	code, stdout, stderr := runCLI(t, "--attach", "dev")
	if code != 1 {
		t.Errorf("expected exit 1, got %d", code)
	}
	if !strings.Contains(stdout, "Error:") || !strings.Contains(stdout, "attach failed") {
		t.Errorf("expected error message on stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr, got %q", stderr)
	}
	if len(*created) != 1 || (*created)[0] != "dev" {
		t.Errorf("expected create for dev, got %v", *created)
	}
}

func TestRunAttachUsageErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "missing name", args: []string{"--attach"}, wantErr: "option --attach requires a session name"},
		{name: "empty equals name", args: []string{"--attach="}, wantErr: "option --attach requires a session name"},
		{name: "empty name", args: []string{"--attach", ""}, wantErr: "option --attach requires a session name"},
		{name: "leading dash name", args: []string{"--attach", "-v"}, wantErr: `invalid session name "-v"`},
		{name: "option as name", args: []string{"--attach", "--help"}, wantErr: `invalid session name "--help"`},
		{name: "extra argument", args: []string{"--attach", "dev", "extra"}, wantErr: "too many arguments"},
		{name: "extra argument after equals form", args: []string{"--attach=dev", "extra"}, wantErr: "too many arguments"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := stubGetSessions(t, []Session{{Name: "dev"}}, nil)

			code, stdout, stderr := runCLI(t, tt.args...)
			if code != 2 {
				t.Errorf("expected exit 2, got %d", code)
			}
			if stdout != "" {
				t.Errorf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Errorf("expected stderr to contain %q, got %q", tt.wantErr, stderr)
			}
			if !strings.Contains(stderr, usageLine) {
				t.Errorf("expected stderr to contain usage %q, got %q", usageLine, stderr)
			}
			if *calls != 0 {
				t.Errorf("usage error must not look up sessions, got %d calls", *calls)
			}
		})
	}
}

// startPrivateTmux points every tmux command of the test at an isolated server
// holding the given sessions, so real user sessions are never touched. It
// returns a function that runs tmux and reports trimmed output and success.
func startPrivateTmux(t *testing.T, names ...string) func(args ...string) (string, bool) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	// t.TempDir can exceed the unix socket path length limit.
	dir, err := os.MkdirTemp("/tmp", "tmgr-it-")
	if err != nil {
		t.Fatalf("create socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("TMUX_TMPDIR", dir)
	setInsideTmux(t, false)

	tmux := func(args ...string) (string, bool) {
		out, err := exec.Command("tmux", args...).CombinedOutput()
		return strings.TrimRight(string(out), "\n"), err == nil
	}
	t.Cleanup(func() { tmux("kill-server") })
	for _, name := range names {
		if out, ok := tmux("-f", "/dev/null", "new-session", "-d", "-s", name); !ok {
			t.Skipf("tmux environment unavailable: %s", out)
		}
	}
	return tmux
}

// sessionIDs returns the session IDs of the private server keyed by name.
func sessionIDs(t *testing.T, tmux func(...string) (string, bool)) map[string]string {
	t.Helper()
	out, ok := tmux("list-sessions", "-F", "#{session_id} #{session_name}")
	if !ok {
		t.Fatalf("list-sessions: %s", out)
	}
	ids := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		id, name, _ := strings.Cut(line, " ")
		ids[name] = id
	}
	return ids
}

// loadModel returns a model listing the live sessions with the cursor on name.
func loadModel(t *testing.T, name string) model {
	t.Helper()
	sessions, err := getSessions()
	if err != nil {
		t.Fatalf("getSessions: %v", err)
	}
	m := initialModel(sessions)
	for i, session := range sessions {
		if session.Name == name {
			m.cursor = i
			return m
		}
	}
	t.Fatalf("session %q not listed in %+v", name, sessions)
	return m
}

// enterTarget presses enter in the session list and returns the ID of the
// session tmux resolves the resulting attach target to.
func enterTarget(t *testing.T, m model, tmux func(...string) (string, bool)) (string, bool) {
	t.Helper()
	attached, _ := stubActivation(t, nil, nil)
	if err := activateSelected(pressKey(m, "enter")); err != nil {
		t.Fatalf("activateSelected: %v", err)
	}
	if len(*attached) != 1 {
		t.Fatalf("expected one attach, got %v", *attached)
	}
	out, ok := tmux("list-windows", "-t", (*attached)[0], "-F", "#{session_id}")
	if !ok {
		t.Logf("attach target %q: %s", (*attached)[0], out)
	}
	return out, ok
}

// Renaming re-sorts the list; enter must still attach to the renamed session,
// whatever name tmux stored for it.
func TestRenameThenEnterAttachesRenamedSessionIntegration(t *testing.T) {
	for _, newName := range []string{"zapp", "z.app", "z:app", "z:1:0", "z app"} {
		t.Run(newName, func(t *testing.T) {
			tmux := startPrivateTmux(t, "alpha", "beta", "gamma")
			want := sessionIDs(t, tmux)["alpha"]

			m, _ := pressKey(loadModel(t, "alpha"), "r").(model)
			m.newName = newName
			m, _ = pressKey(m, "enter").(model)
			if m.createErr != "" {
				t.Fatalf("rename failed: %s", m.createErr)
			}

			if got, _ := enterTarget(t, m, tmux); got != want {
				t.Errorf("enter after rename targets %q, want renamed session %q (highlighted %+v)", got, want, m.sessions[m.cursor])
			}
			if name := m.sessions[m.cursor].Name; sessionIDs(t, tmux)[name] != want {
				t.Errorf("highlighted name %q is not the renamed session's name", name)
			}
		})
	}
}

func TestCreateThenEnterAttachesCreatedSessionIntegration(t *testing.T) {
	for _, newName := range []string{"zapp", "z.app", "z:app"} {
		t.Run(newName, func(t *testing.T) {
			tmux := startPrivateTmux(t, "alpha", "beta")
			before := sessionIDs(t, tmux)

			m, _ := pressKey(loadModel(t, "alpha"), "n").(model)
			m.newSessionName = newName
			m, _ = pressKey(m, "enter").(model)
			if m.createErr != "" {
				t.Fatalf("create failed: %s", m.createErr)
			}

			got, ok := enterTarget(t, m, tmux)
			if !ok || got == before["alpha"] || got == before["beta"] {
				t.Errorf("enter after create targets %q, want the created session (highlighted %+v)", got, m.sessions[m.cursor])
			}
		})
	}
}

// The list is a snapshot: a session renamed elsewhere must still be the one
// attached, not another session whose name starts with the old name.
func TestEnterAfterExternalRenameIntegration(t *testing.T) {
	tmux := startPrivateTmux(t, "dev", "dev-api")
	want := sessionIDs(t, tmux)["dev"]
	m := loadModel(t, "dev")
	if out, ok := tmux("rename-session", "-t", "=dev", "other"); !ok {
		t.Fatalf("rename-session: %s", out)
	}

	if got, _ := enterTarget(t, m, tmux); got != want {
		t.Errorf("enter targets %q, want %q", got, want)
	}
}

func TestEnterAfterExternalKillIntegration(t *testing.T) {
	tmux := startPrivateTmux(t, "dev", "dev-api")
	m := loadModel(t, "dev")
	if out, ok := tmux("kill-session", "-t", "=dev"); !ok {
		t.Fatalf("kill-session: %s", out)
	}

	if got, ok := enterTarget(t, m, tmux); ok {
		t.Errorf("enter on a killed session must not reach another session, got %q", got)
	}
}

func TestRenameKilledSessionLeavesOthersIntegration(t *testing.T) {
	tmux := startPrivateTmux(t, "dev", "dev-api")
	m := loadModel(t, "dev")
	if out, ok := tmux("kill-session", "-t", "=dev"); !ok {
		t.Fatalf("kill-session: %s", out)
	}

	m, _ = pressKey(m, "r").(model)
	m.newName = "oops"
	m, _ = pressKey(m, "enter").(model)
	if m.createErr == "" {
		t.Error("expected an error when renaming a killed session")
	}
	if _, ok := sessionIDs(t, tmux)["dev-api"]; !ok {
		t.Error("renaming a killed session must not rename dev-api")
	}
}

// Terminals deliver pasted text as one message holding several runes. Pasted
// words that match a key name, such as "esc", are text and not that key.
func TestPasteIntoNameInputs(t *testing.T) {
	for _, text := range []string{"z.app", "café", "esc", "enter", "backspace"} {
		t.Run(text, func(t *testing.T) {
			// Not pressKey, which would send the real key for these names.
			paste := func(m model) model {
				updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
				return updated.(model)
			}
			list := initialModel([]Session{{ID: "$0", Name: "alpha"}})

			m, _ := pressKey(list, "r").(model)
			m = paste(m)
			if want := "alpha" + text; !m.renaming || m.newName != want {
				t.Errorf("rename input = %q (renaming=%v), want %q", m.newName, m.renaming, want)
			}

			m, _ = pressKey(list, "n").(model)
			m = paste(m)
			if !m.creating || m.newSessionName != text {
				t.Errorf("create input = %q (creating=%v), want %q", m.newSessionName, m.creating, text)
			}
		})
	}
}

func TestNameInputSpaceAndIgnoredKeys(t *testing.T) {
	m, _ := pressKey(initialModel(nil), "n").(model)
	for _, msg := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("a")},
		{Type: tea.KeySpace, Runes: []rune(" ")},
		{Type: tea.KeyRunes, Runes: []rune("x"), Alt: true},
		{Type: tea.KeyUp},
		{Type: tea.KeyTab},
		{Type: tea.KeyRunes, Runes: []rune("b")},
	} {
		updated, _ := m.Update(msg)
		m = updated.(model)
	}
	if m.newSessionName != "a b" {
		t.Errorf("create input = %q, want %q", m.newSessionName, "a b")
	}
}

// Errors about a session that no longer exists must name it the way the user
// sees it, not by tmux ID, including when it was the server's last session.
func TestClosedSessionErrorsUseNameIntegration(t *testing.T) {
	for _, names := range [][]string{{"dev", "dev-api"}, {"dev"}} {
		t.Run(fmt.Sprintf("%d sessions", len(names)), func(t *testing.T) {
			tmux := startPrivateTmux(t, names...)
			m := loadModel(t, "dev")
			if out, ok := tmux("kill-session", "-t", "=dev"); !ok {
				t.Fatalf("kill-session: %s", out)
			}
			const want = `session "dev" no longer exists`

			// Safe to call for real: the missing session is reported before
			// this process would be replaced.
			setInsideTmux(t, false)
			if err := activateSelected(pressKey(m, "enter")); err == nil || err.Error() != want {
				t.Errorf("attach error = %v, want %s", err, want)
			}
			if err := switchClient(m.sessions[m.cursor]); err == nil || err.Error() != want {
				t.Errorf("switch error = %v, want %s", err, want)
			}

			m, _ = pressKey(m, "r").(model)
			m.newName = "oops"
			m, _ = pressKey(m, "enter").(model)
			if m.createErr != want {
				t.Errorf("rename error = %q, want %s", m.createErr, want)
			}
		})
	}
}

// terminal is a real terminal running tmgr: a pane of a second tmux server.
type terminal struct {
	t    *testing.T
	tmux func(args ...string) (string, bool)
}

// startInTerminal runs tmgr in a real terminal against the private server of
// startPrivateTmux, which must have been called first.
func startInTerminal(t *testing.T, tmux func(...string) (string, bool), args string) terminal {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	outer := func(args ...string) (string, bool) {
		return tmux(append([]string{"-L", "outer", "-f", "/dev/null"}, args...)...)
	}
	t.Cleanup(func() { outer("kill-server") })
	command := fmt.Sprintf("env -u TMUX TERM=screen TMGR_TEST_RUN_MAIN=1 '%s' %s; sleep 60", exe, args)
	if out, ok := outer("new-session", "-d", "-s", "host", "-x", "100", "-y", "30", command); !ok {
		t.Fatalf("start terminal: %s", out)
	}
	return terminal{t: t, tmux: outer}
}

// waitFor polls until get returns a value containing want.
func waitFor(t *testing.T, what, want string, get func() string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = get(); strings.Contains(got, want) {
			return
		}
	}
	t.Fatalf("%s: want %q, got:\n%s", what, want, got)
}

func (term terminal) waitScreen(want string) {
	term.t.Helper()
	waitFor(term.t, "screen", want, func() string {
		out, _ := term.tmux("capture-pane", "-p", "-t", "host")
		return out
	})
}

// send presses one key, given by its tmux key name.
func (term terminal) send(key string) {
	term.t.Helper()
	if out, ok := term.tmux("send-keys", "-t", "host", key); !ok {
		term.t.Fatalf("send-keys %q: %s", key, out)
	}
}

func (term terminal) paste(text string) {
	term.t.Helper()
	if out, ok := term.tmux("set-buffer", text, ";", "paste-buffer", "-t", "host"); !ok {
		term.t.Fatalf("paste %q: %s", text, out)
	}
}

// waitClient waits until the client of the private server shows session id.
func waitClient(t *testing.T, tmux func(...string) (string, bool), id string) {
	t.Helper()
	waitFor(t, "attached session", "["+id+"]", func() string {
		out, _ := tmux("list-clients", "-F", "[#{session_id}]")
		return out
	})
}

// End to end: rename with a pasted name, attach, then switch from inside tmux.
func TestTerminalRenameAttachSwitchIntegration(t *testing.T) {
	tmux := startPrivateTmux(t, "alpha", "beta", "gamma")
	ids := sessionIDs(t, tmux)
	term := startInTerminal(t, tmux, "")

	term.waitScreen("> alpha")
	term.send("r")
	term.waitScreen("Rename session to: alpha")
	term.paste(".app")
	term.waitScreen("Rename session to: alpha.app")
	for range "alpha.app" {
		term.send("BSpace")
	}
	term.waitScreen("Rename session to: █")
	term.paste("z.app")
	term.waitScreen("Rename session to: z.app")
	term.send("Enter")
	term.waitScreen("> z")
	// Older tmux versions store "z.app" as "z_app".
	stored, ok := tmux("display-message", "-p", "-t", ids["alpha"]+":", "#{session_name}")
	if !ok || (stored != "z.app" && stored != "z_app") {
		t.Fatalf("session name after rename = %q, want z.app or z_app", stored)
	}
	term.waitScreen("> " + stored)
	term.send("Enter")
	waitClient(t, tmux, ids["alpha"])

	// Run tmgr inside the attached session; its first entry is beta.
	exe, _ := os.Executable()
	if out, ok := tmux("new-window", "-t", ids["alpha"]+":", "env TMGR_TEST_RUN_MAIN=1 '"+exe+"'"); !ok {
		t.Fatalf("new-window: %s", out)
	}
	term.waitScreen("> beta")
	term.send("Down")
	term.waitScreen("> gamma")
	term.send("Enter")
	waitClient(t, tmux, ids["gamma"])
}

func TestTerminalAttachClosedSessionIntegration(t *testing.T) {
	tmux := startPrivateTmux(t, "dev", "dev-api")
	term := startInTerminal(t, tmux, "")
	term.waitScreen("> dev ")
	if out, ok := tmux("kill-session", "-t", "=dev"); !ok {
		t.Fatalf("kill-session: %s", out)
	}
	term.send("Enter")
	term.waitScreen(`session "dev" no longer exists`)
}

func TestTerminalAttachByNameIntegration(t *testing.T) {
	for _, name := range []string{"dev", "z.app", "z:app"} {
		t.Run(name, func(t *testing.T) {
			tmux := startPrivateTmux(t, "alpha", "dev-api", name)
			// Other tmux versions may store a different name for '.' and ':'.
			ids := sessionIDs(t, tmux)
			for stored, id := range ids {
				if stored != "alpha" && stored != "dev-api" {
					startInTerminal(t, tmux, "'"+stored+"'")
					waitClient(t, tmux, id)
				}
			}
		})
	}
}

// --attach must create the session once and reach that same session afterwards,
// never one with a similar name.
func TestAttachOrCreateIntegration(t *testing.T) {
	for _, name := range []string{"dev", "z.app", "z:app"} {
		t.Run(name, func(t *testing.T) {
			tmux := startPrivateTmux(t, "alpha", "dev-api")
			attached, _ := stubActivation(t, nil, nil)

			for i := 0; i < 2; i++ {
				if code, stdout, stderr := runCLI(t, "--attach", name); code != 0 {
					t.Fatalf("exit %d: %s%s", code, stdout, stderr)
				}
			}
			ids := sessionIDs(t, tmux)
			if len(ids) != 3 {
				t.Errorf("expected one created session, got %v", ids)
			}
			for _, id := range *attached {
				if id == ids["alpha"] || id == ids["dev-api"] {
					t.Errorf("attached to %s, an unrelated session of %v", id, ids)
				}
			}
			if len(*attached) != 2 || (*attached)[0] != (*attached)[1] {
				t.Errorf("expected the same session twice, got %v", *attached)
			}
		})
	}
}

func TestTerminalAttachOrCreateIntegration(t *testing.T) {
	tmux := startPrivateTmux(t, "alpha", "dev-api")
	startInTerminal(t, tmux, "--attach dev")
	waitFor(t, "attached session", "[dev]", func() string {
		out, _ := tmux("list-clients", "-F", "[#{session_name}]")
		return out
	})
}
