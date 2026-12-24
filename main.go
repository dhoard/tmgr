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
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// version is set via ldflags at build time
var version = "dev"

// Session represents a tmux session
type Session struct {
	Name     string
	Windows  int
	Attached bool
}

// Styles for the TUI
var (
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FAFAFA")).
			Background(lipgloss.Color("#7D56F4")).
			Padding(0, 1)

	selectedStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#7D56F4")).
			Background(lipgloss.Color("#FAFAFA")).
			Padding(0, 1)

	normalStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FAFAFA")).
			Padding(0, 1)

	dimStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")).
			Padding(0, 1)

	helpStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")).
			Italic(true)

	errorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF0000")).
			Bold(true)
)

// model represents the Bubble Tea model
type model struct {
	sessions       []Session
	cursor         int
	selected       *Session
	quitting       bool
	renaming       bool
	newName        string
	creating       bool
	newSessionName string
	createErr      string
	insideTmux     bool
}

// Test seams for the tmux-backed functions used in the create and rename flows
var (
	createSessionFn = createSession
	renameSessionFn = renameSession
	getSessionsFn   = getSessions
)

// Initial model
func initialModel(sessions []Session) model {
	return model{
		sessions:   sessions,
		cursor:     0,
		insideTmux: detectInsideTmux(),
	}
}

// Init initializes the Bubble Tea model
func (m model) Init() tea.Cmd {
	return nil
}

// Update handles user input and updates the model
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Handle rename mode
		if m.renaming {
			switch msg.String() {
			case "ctrl+c":
				m.quitting = true
				return m, tea.Quit

			case "esc":
				m.renaming = false
				m.newName = ""
				return m, nil

			case "enter":
				if m.newName != "" && m.newName != m.sessions[m.cursor].Name {
					err := renameSessionFn(m.sessions[m.cursor].Name, m.newName)
					if err != nil {
						m.createErr = err.Error()
					} else {
						m.createErr = ""
						m.sessions[m.cursor].Name = m.newName
						// tmux may adjust the name (e.g. ':' and '.' become '_'),
						// so reload the sessions to show the name it actually used.
						if sessions, err := getSessionsFn(); err == nil {
							m.sessions = sessions
							want := tmuxSessionName(m.newName)
							for i, session := range sessions {
								if session.Name == want {
									m.cursor = i
									break
								}
							}
							if m.cursor >= len(m.sessions) {
								m.cursor = len(m.sessions) - 1
							}
							if m.cursor < 0 {
								m.cursor = 0
							}
						}
					}
				}
				m.renaming = false
				m.newName = ""
				return m, nil

			case "backspace":
				m.newName = trimLastRune(m.newName)
				return m, nil

			default:
				if s := msg.String(); isTypedRune(s) {
					m.newName += s
				}
				return m, nil
			}
		}

		// Handle create mode
		if m.creating {
			switch msg.String() {
			case "ctrl+c":
				m.quitting = true
				return m, tea.Quit

			case "esc":
				m.creating = false
				m.newSessionName = ""
				return m, nil

			case "enter":
				if m.newSessionName == "" {
					return m, nil
				}
				name := m.newSessionName
				m.creating = false
				m.newSessionName = ""
				if err := createSessionFn(name); err != nil {
					m.createErr = err.Error()
					return m, nil
				}
				sessions, err := getSessionsFn()
				if err != nil {
					m.createErr = err.Error()
					return m, nil
				}
				m.createErr = ""
				m.sessions = sessions
				for i, session := range sessions {
					if session.Name == name {
						m.cursor = i
						break
					}
				}
				return m, nil

			case "backspace":
				m.newSessionName = trimLastRune(m.newSessionName)
				return m, nil

			default:
				if s := msg.String(); isTypedRune(s) {
					m.newSessionName += s
				}
				return m, nil
			}
		}

		// Normal mode
		switch msg.String() {
		case "ctrl+c", "q", "esc":
			m.quitting = true
			return m, tea.Quit

		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}

		case "down", "j":
			if m.cursor < len(m.sessions)-1 {
				m.cursor++
			}

		case "enter", " ":
			if len(m.sessions) > 0 {
				m.selected = &m.sessions[m.cursor]
				return m, tea.Quit
			}

		case "r":
			if len(m.sessions) > 0 {
				m.renaming = true
				m.newName = m.sessions[m.cursor].Name
				m.createErr = ""
			}

		case "n":
			m.creating = true
			m.newSessionName = ""
			m.createErr = ""
		}
	}

	return m, nil
}

// View renders the TUI
func (m model) View() string {
	if m.quitting {
		return ""
	}

	var s strings.Builder

	// Title
	s.WriteString(titleStyle.Render("tmux session manager"))
	s.WriteString("\n\n")

	if len(m.sessions) == 0 {
		s.WriteString(helpStyle.Render("No tmux sessions found."))
		s.WriteString("\n")
	} else {
		// Session list
		for i, session := range m.sessions {
			cursor := "  "
			if m.cursor == i {
				cursor = "> "
			}

			attachedIndicator := "  "
			if session.Attached {
				attachedIndicator = " •"
			}

			windowLabel := "windows"
			if session.Windows == 1 {
				windowLabel = "window"
			}

			sessionInfo := fmt.Sprintf("%s%-20s %d %s%s", cursor, session.Name, session.Windows, windowLabel, attachedIndicator)

			if m.cursor == i {
				s.WriteString(selectedStyle.Render(sessionInfo))
			} else if session.Attached {
				s.WriteString(dimStyle.Render(sessionInfo))
			} else {
				s.WriteString(normalStyle.Render(sessionInfo))
			}
			s.WriteString("\n")
		}
	}

	// Create input
	if m.creating {
		s.WriteString("\n")
		s.WriteString(fmt.Sprintf("  New session name: %s█", m.newSessionName))
		s.WriteString("\n")
	} else if m.createErr != "" {
		s.WriteString("\n")
		s.WriteString(errorStyle.Render(fmt.Sprintf("  Error: %s", m.createErr)))
		s.WriteString("\n")
	}

	// Rename input
	if m.renaming {
		s.WriteString("\n")
		s.WriteString(fmt.Sprintf("  Rename session to: %s█", m.newName))
		s.WriteString("\n")
	}

	// Help text
	s.WriteString("\n")
	if m.renaming {
		s.WriteString(helpStyle.Render("  enter: confirm • esc: cancel"))
	} else if m.creating {
		s.WriteString(helpStyle.Render("  enter: create • esc: cancel"))
	} else if len(m.sessions) == 0 {
		s.WriteString(helpStyle.Render("  n: create • q/esc: quit"))
	} else {
		action := "attach"
		if m.insideTmux {
			// Attaching from inside a tmux client would nest a session; switch the
			// existing client to the selected session instead.
			action = "switch"
		}
		s.WriteString(helpStyle.Render(fmt.Sprintf("  ↑/↓/j/k: navigate • enter: %s • r: rename • n: new • q/esc: quit", action)))
	}
	s.WriteString("\n")

	return s.String()
}

// createSession creates a detached tmux session
func createSession(name string) error {
	cmd := exec.Command("tmux", "new-session", "-d", "-s", name)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(output)); msg != "" {
			return fmt.Errorf("%s: %w", msg, err)
		}
		return fmt.Errorf("failed to create session: %w", err)
	}
	return nil
}

// tmuxSessionName returns the name tmux stores for a requested session name:
// it replaces ':' and '.' with '_'.
func tmuxSessionName(name string) string {
	return strings.NewReplacer(":", "_", ".", "_").Replace(name)
}

// trimLastRune removes the final rune from s, returning "" for an empty string.
func trimLastRune(s string) string {
	if s == "" {
		return ""
	}
	_, size := utf8.DecodeLastRuneInString(s)
	return s[:len(s)-size]
}

// isTypedRune reports whether a key message string is a single typed rune.
func isTypedRune(s string) bool {
	return utf8.RuneCountInString(s) == 1
}

// renameSession renames a tmux session
func renameSession(oldName, newName string) error {
	cmd := exec.Command("tmux", "rename-session", "-t", oldName, newName)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(output)); msg != "" {
			return fmt.Errorf("%s: %w", msg, err)
		}
		return fmt.Errorf("failed to rename session: %w", err)
	}
	return nil
}

// getSessions retrieves tmux sessions
func getSessions() ([]Session, error) {
	cmd := exec.Command("tmux", "list-sessions", "-F", "#{session_name}:#{session_windows}:#{session_attached}")
	output, err := cmd.Output()
	if err != nil {
		// tmux exits with status 1 if no sessions exist
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return []Session{}, nil
		}
		return nil, fmt.Errorf("failed to run tmux: %w", err)
	}

	lines := strings.TrimSpace(string(output))
	if lines == "" {
		return []Session{}, nil
	}

	sessions := make([]Session, 0, 8)
	for _, line := range strings.Split(lines, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 {
			continue
		}

		name := parts[0]
		windows, _ := strconv.Atoi(parts[1])
		attached := parts[2] == "1"

		sessions = append(sessions, Session{
			Name:     name,
			Windows:  windows,
			Attached: attached,
		})
	}

	return sessions, nil
}

// Test seams for the activation step, which depends on whether tmgr runs inside
// a tmux client session.
var (
	attachSessionFn = attachSession
	switchClientFn  = switchClient
)

// detectInsideTmux reports whether tmgr was started from inside a tmux client
// session. tmux sets TMUX in the environment of every command it runs.
func detectInsideTmux() bool {
	return os.Getenv("TMUX") != ""
}

// tmuxBinary resolves the tmux binary so both activation paths report a
// missing tmux identically.
func tmuxBinary() (string, error) {
	binary, err := exec.LookPath("tmux")
	if err != nil {
		return "", fmt.Errorf("tmux not found: %w", err)
	}
	return binary, nil
}

// attachSession replaces the current process with tmux attach-session for
// the named session. It returns only if the exec fails.
func attachSession(name string) error {
	binary, err := tmuxBinary()
	if err != nil {
		return err
	}

	if err := syscall.Exec(binary, []string{"tmux", "attach-session", "-t", name}, os.Environ()); err != nil {
		return fmt.Errorf("attach to session %q: %w", name, err)
	}
	return nil // unreachable: syscall.Exec replaces the process on success
}

// switchClient points the current tmux client at the named session. Unlike
// attachSession it does not replace the process, so it can report failure.
func switchClient(name string) error {
	binary, err := tmuxBinary()
	if err != nil {
		return err
	}

	cmd := exec.Command(binary, "switch-client", "-t", name)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(output)); msg != "" {
			return fmt.Errorf("%s: %w", msg, err)
		}
		return fmt.Errorf("failed to switch to session %q: %w", name, err)
	}
	return nil
}

// activateSession activates the named session using the action that is valid
// in the current context: attach outside tmux, switch the existing client
// inside tmux.
func activateSession(name string) error {
	if detectInsideTmux() {
		return switchClientFn(name)
	}
	return attachSessionFn(name)
}

// activateSelected activates the selected session, if any. It returns nil
// when no session was selected or when m is not the app's model.
func activateSelected(m tea.Model) error {
	finalModel, ok := m.(model)
	if !ok || finalModel.selected == nil {
		return nil
	}
	return activateSession(finalModel.selected.Name)
}

// findSession returns the session with the exact given name, if present.
func findSession(sessions []Session, name string) (Session, bool) {
	for _, session := range sessions {
		if session.Name == name {
			return session, true
		}
	}
	return Session{}, false
}

// formatSessionList renders the session names in alphabetical order, one per
// line.
func formatSessionList(sessions []Session) string {
	if len(sessions) == 0 {
		return "No tmux sessions found.\n"
	}
	names := make([]string, 0, len(sessions))
	for _, session := range sessions {
		names = append(names, session.Name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		b.WriteString(name)
		b.WriteString("\n")
	}
	return b.String()
}

// cliAction is the top-level command selected by parseArgs.
type cliAction int

const (
	actionTUI cliAction = iota
	actionHelp
	actionList
	actionVersion
	actionAttach
	actionAttachOrCreate
)

// cliArgs holds the parsed command line.
type cliArgs struct {
	action  cliAction
	session string
}

// usageLine is the one-line usage summary printed for usage errors.
const usageLine = "usage: tmgr [--help] [--list] [--version] [--attach <name>] [session-name]"

// helpText is the plain-text help printed by --help.
const helpText = `tmgr - terminal UI for managing tmux sessions

Usage:
  tmgr [options] [session-name]

Arguments:
  session-name    Attach directly to the named tmux session. When tmgr runs
                  inside tmux, the current client is switched to it instead.
                  If the session does not exist, the available session names
                  are printed and tmgr exits with status 1.

Options:
  --attach <name> Attach to the named tmux session, creating it when it does
                  not exist. When tmgr runs inside tmux, the current client is
                  switched to it instead.
  --help          Show this help and exit
  --list          List tmux session names, one per line, and exit
  --version       Show version information and exit

Examples:
  tmgr                Open the interactive session list
  tmgr dev            Attach to (or switch to) the session named dev
  tmgr --attach dev   Attach to the session named dev, creating it if needed
  tmgr --list         Print the available session names

Short options are not supported; use the long options listed above.
`

// parseArgs interprets the command-line arguments. It accepts one of the long
// options or a session name, optionally with a value for --attach. Any other
// argument starting with '-' is rejected, so no short options are recognized.
func parseArgs(args []string) (cliArgs, error) {
	if len(args) == 0 {
		return cliArgs{action: actionTUI}, nil
	}

	if args[0] == "--attach" || strings.HasPrefix(args[0], "--attach=") {
		return parseAttach(args)
	}

	if len(args) > 1 {
		return cliArgs{}, fmt.Errorf("too many arguments")
	}

	arg := args[0]
	switch arg {
	case "--help":
		return cliArgs{action: actionHelp}, nil
	case "--list":
		return cliArgs{action: actionList}, nil
	case "--version":
		return cliArgs{action: actionVersion}, nil
	}
	if strings.HasPrefix(arg, "-") {
		return cliArgs{}, fmt.Errorf("unknown option %q", arg)
	}
	return cliArgs{action: actionAttach, session: arg}, nil
}

// parseAttach parses "--attach <name>" or "--attach=<name>". The session name
// must be present and must not start with '-', which tmux would misread as an
// option.
func parseAttach(args []string) (cliArgs, error) {
	var name string
	if args[0] == "--attach" {
		if len(args) < 2 {
			return cliArgs{}, fmt.Errorf("option --attach requires a session name")
		}
		if len(args) > 2 {
			return cliArgs{}, fmt.Errorf("too many arguments")
		}
		name = args[1]
	} else {
		if len(args) > 1 {
			return cliArgs{}, fmt.Errorf("too many arguments")
		}
		name = strings.TrimPrefix(args[0], "--attach=")
	}

	if name == "" {
		return cliArgs{}, fmt.Errorf("option --attach requires a session name")
	}
	if strings.HasPrefix(name, "-") {
		return cliArgs{}, fmt.Errorf("invalid session name %q: must not start with '-'", name)
	}
	return cliArgs{action: actionAttachOrCreate, session: name}, nil
}

// run executes the command line described by args and returns the process exit
// code: 0 on success, 1 on runtime errors, 2 on usage errors.
func run(args []string, stdout, stderr io.Writer) int {
	opts, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "tmgr: %v\n\n%s\n", err, usageLine)
		return 2
	}

	switch opts.action {
	case actionHelp:
		fmt.Fprint(stdout, helpText)
		return 0
	case actionVersion:
		fmt.Fprintf(stdout, "tmgr %s\n", version)
		return 0
	}

	sessions, err := getSessionsFn()
	if err != nil {
		fmt.Fprintln(stdout, errorStyle.Render(fmt.Sprintf("Error: %v", err)))
		return 1
	}

	switch opts.action {
	case actionList:
		fmt.Fprint(stdout, formatSessionList(sessions))
		return 0
	case actionAttach:
		if _, ok := findSession(sessions, opts.session); !ok {
			fmt.Fprint(stdout, formatSessionList(sessions))
			return 1
		}
		return activateAndReport(opts.session, stdout)
	case actionAttachOrCreate:
		return attachOrCreate(opts.session, sessions, stdout)
	}

	p := tea.NewProgram(initialModel(sessions))
	m, err := p.Run()
	if err != nil {
		fmt.Fprintln(stdout, errorStyle.Render(fmt.Sprintf("Error: %v", err)))
		return 1
	}

	// Activate the selected session, if any. Outside tmux this process is
	// replaced by tmux on success, so attach errors are the only return; inside
	// tmux the existing client is switched and failures are reported here.
	if err := activateSelected(m); err != nil {
		fmt.Fprintln(stdout, errorStyle.Render(fmt.Sprintf("Error: %v", err)))
		return 1
	}
	return 0
}

// activateAndReport activates the named session and reports any failure,
// returning the process exit code.
func activateAndReport(name string, stdout io.Writer) int {
	if err := activateSession(name); err != nil {
		fmt.Fprintln(stdout, errorStyle.Render(fmt.Sprintf("Error: %v", err)))
		return 1
	}
	return 0
}

// attachOrCreate activates the named session, creating it detached first when
// it does not exist. The name is normalized with tmuxSessionName so the
// lookup, create, and activation all use the name tmux stores. If creation
// fails but the session exists when re-listed (a concurrent creator won the
// race), activation still proceeds. A session created here is kept even if
// activation fails.
func attachOrCreate(name string, sessions []Session, stdout io.Writer) int {
	target := tmuxSessionName(name)

	if _, ok := findSession(sessions, target); !ok {
		if err := createSessionFn(target); err != nil {
			refreshed, getErr := getSessionsFn()
			if getErr != nil {
				fmt.Fprintln(stdout, errorStyle.Render(fmt.Sprintf("Error: %v", err)))
				return 1
			}
			if _, ok := findSession(refreshed, target); !ok {
				fmt.Fprintln(stdout, errorStyle.Render(fmt.Sprintf("Error: %v", err)))
				return 1
			}
		}
	}

	return activateAndReport(target, stdout)
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
