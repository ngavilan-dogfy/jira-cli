package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const editorGuidePrefix = "# jira:"

// openInEditor opens initial text (plus optional guide lines prefixed with
// "# jira:") in $VISUAL / $EDITOR / vi and returns the edited markdown with
// guide lines stripped.
func openInEditor(name, initial string, guideLines ...string) (string, error) {
	f, err := os.CreateTemp("", "jira-"+name+"-*.md")
	if err != nil {
		return "", err
	}
	path := f.Name()
	defer os.Remove(path)

	var buf strings.Builder
	if initial != "" {
		buf.WriteString(initial)
		if !strings.HasSuffix(initial, "\n") {
			buf.WriteString("\n")
		}
	}
	if len(guideLines) > 0 {
		if initial != "" {
			buf.WriteString("\n")
		} else {
			buf.WriteString("\n\n")
		}
		for _, g := range guideLines {
			buf.WriteString(editorGuidePrefix + " " + g + "\n")
		}
	}
	if _, err := f.WriteString(buf.String()); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("editor %q failed: %w", editor, err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return stripEditorGuide(string(raw)), nil
}

func stripEditorGuide(text string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), editorGuidePrefix) {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
