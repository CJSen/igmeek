package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// Printer is the single output surface. Every human-facing line goes through it
// so that --json can stay machine-readable and --verbose can stay on stderr.
type Printer struct {
	Out     io.Writer
	Err     io.Writer
	JSON    bool
	Verbose bool
	// Quiet suppresses progress chatter but never errors.
	Quiet bool
}

func New() *Printer {
	return &Printer{Out: os.Stdout, Err: os.Stderr}
}

func (p *Printer) Printf(format string, a ...any) {
	fmt.Fprintf(p.Out, format, a...)
}

func (p *Printer) Println(a ...any) {
	fmt.Fprintln(p.Out, a...)
}

// Step prints an in-progress line to stderr; stdout is reserved for results.
func (p *Printer) Step(format string, a ...any) {
	if p.JSON || p.Quiet {
		return
	}
	fmt.Fprintf(p.Err, format+"\n", a...)
}

func (p *Printer) Debugf(format string, a ...any) {
	if !p.Verbose {
		return
	}
	fmt.Fprintf(p.Err, "  \033[2m· "+format+"\033[0m\n", a...)
}

func (p *Printer) Warnf(format string, a ...any) {
	fmt.Fprintf(p.Err, "警告: "+format+"\n", a...)
}

func (p *Printer) Errorf(format string, a ...any) {
	fmt.Fprintf(p.Err, "错误: "+format+"\n", a...)
}

// Emit writes the machine-readable form. Text mode falls back to fallback(fn).
func (p *Printer) Emit(v any, fallback func()) {
	if !p.JSON {
		fallback()
		return
	}
	enc := json.NewEncoder(p.Out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// EmitJSON always writes JSON, used by --json only paths that have no text form.
func (p *Printer) EmitJSON(v any) {
	enc := json.NewEncoder(p.Out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// Confirm asks a yes/no question. --yes and non-tty both answer yes.
func (p *Printer) Confirm(question string, yes bool) bool {
	if yes {
		return true
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return true
	}
	fmt.Fprintf(p.Err, "%s [Y/n] ", question)
	var answer string
	_, err := fmt.Fscanln(os.Stdin, &answer)
	if err != nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "", "y", "yes":
		return true
	default:
		return false
	}
}

// ConfirmDefault asks a yes/no question with an explicit default. --yes forces
// a yes; a non-tty stdin answers the default instead of guessing, because the
// dangerous questions are exactly the ones nobody can answer in a pipe.
func (p *Printer) ConfirmDefault(question string, def, yes bool) bool {
	if yes {
		return true
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return def
	}
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	fmt.Fprintf(p.Err, "%s %s ", question, hint)
	var answer string
	if _, err := fmt.Fscanln(os.Stdin, &answer); err != nil {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "":
		return def
	case "y", "yes":
		return true
	default:
		return false
	}
}

// Ask prompts for a line of input on stderr and reads one from stdin.
func (p *Printer) Ask(question string) (string, error) {
	fmt.Fprintf(p.Err, "%s: ", question)
	var answer string
	_, err := fmt.Fscanln(os.Stdin, &answer)
	return strings.TrimSpace(answer), err
}

// Table renders rows as a simple aligned table, padding by display width of the
// first row's cells.
func (p *Printer) Table(headers []string, rows [][]string) {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = runewidth(h)
	}
	for _, r := range rows {
		for i := range headers {
			if i < len(r) {
				if w := runewidth(r[i]); w > widths[i] {
					widths[i] = w
				}
			}
		}
	}
	var b strings.Builder
	for i, h := range headers {
		b.WriteString(pad(h, widths[i]))
		if i < len(headers)-1 {
			b.WriteString("  ")
		}
	}
	p.Println(strings.TrimRight(b.String(), " "))
	b.Reset()
	for _, r := range rows {
		b.Reset()
		for i := range headers {
			cell := ""
			if i < len(r) {
				cell = r[i]
			}
			b.WriteString(pad(cell, widths[i]))
			if i < len(headers)-1 {
				b.WriteString("  ")
			}
		}
		p.Println(strings.TrimRight(b.String(), " "))
	}
}

func pad(s string, width int) string {
	gap := width - runewidth(s)
	if gap <= 0 {
		return s
	}
	return s + strings.Repeat(" ", gap)
}

// runewidth counts CJK runes as two columns so tables line up in a Chinese UI.
func runewidth(s string) int {
	w := 0
	for _, r := range s {
		switch {
		case r < 0x1100:
			w++
		case r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf) ||
			(r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) ||
			(r >= 0xfe30 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) ||
			(r >= 0xffe0 && r <= 0xffe6) || (r >= 0x1f300 && r <= 0x1f9ff)):
			w += 2
		default:
			w++
		}
	}
	return w
}
