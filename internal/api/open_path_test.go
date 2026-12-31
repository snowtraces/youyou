package api

import "testing"

func TestFileURLForWindowsPath(t *testing.T) {
	got := fileURL("C:/Users/A Person/report.txt")
	want := "file:///C:/Users/A%20Person/report.txt"
	if got != want {
		t.Fatalf("fileURL() = %q, want %q", got, want)
	}
}
