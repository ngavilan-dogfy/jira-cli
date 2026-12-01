package cmd

import "testing"

func TestStripEditorGuidePreservesMarkdownHeadings(t *testing.T) {
	raw := "# Summary\n\nSome **markdown** text.\n\n# jira: Commenting on PROJ-1\n# jira: Leave empty to cancel.\n"
	got := stripEditorGuide(raw)
	want := "# Summary\n\nSome **markdown** text."
	if got != want {
		t.Fatalf("stripEditorGuide()\ngot:  %q\nwant: %q", got, want)
	}
}
