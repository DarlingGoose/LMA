package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
)

type wizardFieldKind int

const (
	wizardFieldText wizardFieldKind = iota
	wizardFieldSelect
	wizardFieldMultiSelect
)

type wizardOption struct {
	Value       string
	Label       string
	Description string
}

type wizardField struct {
	Key         string
	Title       string
	Description string
	Placeholder string
	Default     string
	Kind        wizardFieldKind
	Options     []wizardOption
	Validate    func(value string, answers map[string]string) error
	// DynamicDefault optionally computes a default value from earlier answers.
	DynamicDefault func(answers map[string]string) string
	// SkipWhen optionally skips this step based on earlier answers.
	SkipWhen func(answers map[string]string) bool
}

func isInteractiveTTY(in io.Reader, out io.Writer) bool {
	inFile, okIn := in.(*os.File)
	outFile, okOut := out.(*os.File)
	if !okIn || !okOut {
		return false
	}
	return isatty.IsTerminal(inFile.Fd()) && isatty.IsTerminal(outFile.Fd())
}

type wizardModel struct {
	title    string
	subtitle string
	fields   []wizardField
	answers  map[string]string

	step      int
	input     string
	cursorIdx int
	selected  map[string]bool
	errMsg    string
	confirmed bool
	canceled  bool
}

func newWizardModel(title, subtitle string, fields []wizardField) wizardModel {
	m := wizardModel{
		title:    title,
		subtitle: subtitle,
		fields:   fields,
		answers:  make(map[string]string, len(fields)),
		selected: make(map[string]bool),
	}
	m.loadStepForward(0)
	return m
}

func (m *wizardModel) loadStepForward(idx int) {
	for idx < len(m.fields) && m.fields[idx].SkipWhen != nil && m.fields[idx].SkipWhen(m.answers) {
		delete(m.answers, m.fields[idx].Key)
		idx++
	}
	m.loadStep(idx)
}

func (m *wizardModel) loadStepBackward(idx int) {
	for idx > 0 && m.fields[idx].SkipWhen != nil && m.fields[idx].SkipWhen(m.answers) {
		idx--
	}
	if idx >= 0 && idx < len(m.fields) && m.fields[idx].SkipWhen != nil && m.fields[idx].SkipWhen(m.answers) {
		m.loadStepForward(0)
		return
	}
	m.loadStep(idx)
}

func (m *wizardModel) loadStep(idx int) {
	m.step = idx
	m.errMsg = ""
	if idx < 0 || idx >= len(m.fields) {
		return
	}
	f := m.fields[idx]
	val, has := m.answers[f.Key]
	if !has {
		if f.DynamicDefault != nil {
			val = f.DynamicDefault(m.answers)
		} else {
			val = f.Default
		}
	}
	switch f.Kind {
	case wizardFieldText:
		m.input = val
	case wizardFieldSelect:
		m.cursorIdx = 0
		for i, opt := range f.Options {
			if opt.Value == val {
				m.cursorIdx = i
				break
			}
		}
	case wizardFieldMultiSelect:
		m.cursorIdx = 0
		m.selected = make(map[string]bool)
		for _, part := range strings.Split(val, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				m.selected[clean] = true
			}
		}
	}
}

func (m wizardModel) Init() tea.Cmd { return nil }

func (m wizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}

	// Global cancel shortcuts always work immediately.
	switch key.String() {
	case "ctrl+c", "esc":
		m.canceled = true
		return m, tea.Quit
	}

	// Review & Confirm screen (after last field).
	if m.step >= len(m.fields) {
		switch key.String() {
		case "enter", "y", "Y":
			m.confirmed = true
			return m, tea.Quit
		case "shift+tab", "backspace", "left":
			m.loadStepBackward(len(m.fields) - 1)
			return m, nil
		case "n", "N", "q":
			m.canceled = true
			return m, tea.Quit
		}
		return m, nil
	}

	f := m.fields[m.step]

	if key.String() == "shift+tab" {
		if m.step > 0 {
			m.loadStepBackward(m.step - 1)
		}
		return m, nil
	}

	if f.Kind == wizardFieldMultiSelect {
		switch key.String() {
		case "up", "k":
			if m.cursorIdx > 0 {
				m.cursorIdx--
			}
		case "down", "j":
			if m.cursorIdx < len(f.Options)-1 {
				m.cursorIdx++
			}
		case " ":
			val := f.Options[m.cursorIdx].Value
			m.selected[val] = !m.selected[val]
			m.errMsg = ""
		case "enter", "tab":
			var chosen []string
			for _, opt := range f.Options {
				if m.selected[opt.Value] {
					chosen = append(chosen, opt.Value)
				}
			}
			joined := strings.Join(chosen, ",")
			if f.Validate != nil {
				if err := f.Validate(joined, m.answers); err != nil {
					m.errMsg = err.Error()
					return m, nil
				}
			}
			m.answers[f.Key] = joined
			m.loadStepForward(m.step + 1)
		}
		return m, nil
	}

	if f.Kind == wizardFieldSelect {
		switch key.String() {
		case "up", "k":
			if m.cursorIdx > 0 {
				m.cursorIdx--
			}
		case "down", "j":
			if m.cursorIdx < len(f.Options)-1 {
				m.cursorIdx++
			}
		case "enter", "tab":
			val := f.Options[m.cursorIdx].Value
			if f.Validate != nil {
				if err := f.Validate(val, m.answers); err != nil {
					m.errMsg = err.Error()
					return m, nil
				}
			}
			m.answers[f.Key] = val
			m.loadStepForward(m.step + 1)
		}
		return m, nil
	}

	// Text field handling
	switch key.Type {
	case tea.KeyEnter, tea.KeyTab:
		val := strings.TrimSpace(m.input)
		if val == "" {
			if f.DynamicDefault != nil {
				val = f.DynamicDefault(m.answers)
			} else {
				val = f.Default
			}
		}
		if f.Validate != nil {
			if err := f.Validate(val, m.answers); err != nil {
				m.errMsg = err.Error()
				return m, nil
			}
		}
		m.answers[f.Key] = val
		m.loadStepForward(m.step + 1)
		return m, nil
	case tea.KeyBackspace:
		if len(m.input) > 0 {
			runes := []rune(m.input)
			m.input = string(runes[:len(runes)-1])
		}
		m.errMsg = ""
		return m, nil
	case tea.KeyCtrlU:
		m.input = ""
		m.errMsg = ""
		return m, nil
	case tea.KeySpace:
		m.input += " "
		m.errMsg = ""
		return m, nil
	case tea.KeyRunes:
		m.input += string(key.Runes)
		m.errMsg = ""
		return m, nil
	}
	return m, nil
}

var (
	wizardBorder = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#8AC6AC")).
			Padding(1, 2).
			Width(68)
	wizardTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#8AC6AC"))
	wizardSubStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("244"))
	wizardStepBadge = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#151719")).
			Background(lipgloss.Color("#8AC6AC")).
			Padding(0, 1)
	wizardInputBox = lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color("#8AC6AC")).
			Padding(0, 1).
			Width(60)
	wizardSelected = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#8AC6AC"))
	wizardErrStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("203"))
	wizardHintStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("242"))
)

func (m wizardModel) View() string {
	var b strings.Builder

	header := wizardTitleStyle.Render(m.title)
	if m.subtitle != "" {
		header += "\n" + wizardSubStyle.Render(m.subtitle)
	}
	b.WriteString(header + "\n\n")

	if m.step >= len(m.fields) {
		b.WriteString(wizardStepBadge.Render("Review & Save") + "\n\n")
		for _, f := range m.fields {
			if f.SkipWhen != nil && f.SkipWhen(m.answers) {
				continue
			}
			val := m.answers[f.Key]
			if val == "" {
				val = "(none)"
			}
			b.WriteString(fmt.Sprintf("  %-26s %s\n", wizardSubStyle.Render(f.Title+":"), val))
		}
		b.WriteString("\n")
		b.WriteString(wizardSelected.Render("Press Enter or y to save") + "  ·  " +
			wizardHintStyle.Render("Shift+Tab: back  ·  Esc / Ctrl+C: cancel"))
		return wizardBorder.Render(b.String()) + "\n"
	}

	f := m.fields[m.step]
	// Compute visible step count for a clean progress badge even when optional steps are skipped.
	visTotal, visIdx := 0, 0
	for i, fld := range m.fields {
		if fld.SkipWhen != nil && fld.SkipWhen(m.answers) {
			continue
		}
		visTotal++
		if i == m.step {
			visIdx = visTotal
		}
	}
	b.WriteString(wizardStepBadge.Render(fmt.Sprintf("Step %d of %d", visIdx, visTotal)) + "\n\n")
	b.WriteString(lipgloss.NewStyle().Bold(true).Render(f.Title) + "\n")
	if f.Description != "" {
		b.WriteString(wizardSubStyle.Render(f.Description) + "\n")
	}
	b.WriteString("\n")

	if f.Kind == wizardFieldText {
		display := m.input
		if display == "" && f.Placeholder != "" {
			display = wizardHintStyle.Render(f.Placeholder)
		} else {
			display += "█"
		}
		b.WriteString(wizardInputBox.Render(display) + "\n")
	} else if f.Kind == wizardFieldMultiSelect {
		for i, opt := range f.Options {
			cursor := "  "
			box := "[ ]"
			if m.selected[opt.Value] {
				box = "[x]"
			}
			label := box + " " + opt.Label
			if i == m.cursorIdx {
				cursor = wizardSelected.Render("▸ ")
				label = wizardSelected.Render(label)
			}
			line := cursor + label
			if opt.Description != "" {
				line += "  " + wizardSubStyle.Render("— "+opt.Description)
			}
			b.WriteString(line + "\n")
		}
	} else {
		for i, opt := range f.Options {
			cursor := "  "
			label := opt.Label
			if i == m.cursorIdx {
				cursor = wizardSelected.Render("▸ ")
				label = wizardSelected.Render(opt.Label)
			}
			line := cursor + label
			if opt.Description != "" {
				line += "  " + wizardSubStyle.Render("— "+opt.Description)
			}
			b.WriteString(line + "\n")
		}
	}

	if m.errMsg != "" {
		b.WriteString("\n" + wizardErrStyle.Render("✗ "+m.errMsg) + "\n")
	}

	b.WriteString("\n")
	switch f.Kind {
	case wizardFieldMultiSelect:
		b.WriteString(wizardHintStyle.Render("↑/↓: move  ·  Space: toggle  ·  Enter: next  ·  Shift+Tab: back  ·  Esc: cancel"))
	case wizardFieldSelect:
		b.WriteString(wizardHintStyle.Render("↑/↓: choose  ·  Enter: next  ·  Shift+Tab: back  ·  Esc / Ctrl+C: cancel"))
	default:
		b.WriteString(wizardHintStyle.Render("Enter: next  ·  Ctrl+U: clear  ·  Shift+Tab: back  ·  Esc / Ctrl+C: cancel"))
	}

	return wizardBorder.Render(b.String()) + "\n"
}

func runWizard(ctx context.Context, in io.Reader, out io.Writer, title, subtitle string, fields []wizardField) (map[string]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m := newWizardModel(title, subtitle, fields)
	p := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out), tea.WithContext(ctx))
	finalModel, err := p.Run()
	if err != nil {
		return nil, err
	}
	res, ok := finalModel.(wizardModel)
	if !ok || res.canceled || !res.confirmed {
		return nil, errSetupCanceled
	}
	return res.answers, nil
}
