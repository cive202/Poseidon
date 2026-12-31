package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

func writeEnvFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWithEnvFileParsesValues(t *testing.T) {
	tests := []struct {
		name, content, want string
	}{
		{"plain", "GEMINI_API_KEY=abc", "abc"},
		{"mixed-case name", "Gemini_API_KEY=abc", "abc"},
		{"export and spaces", "  export GEMINI_API_KEY = abc  ", "abc"},
		{"double quotes", `GEMINI_API_KEY="abc"`, "abc"},
		{"single quotes", `GEMINI_API_KEY='abc'`, "abc"},
		{"equals sign in value", "GEMINI_API_KEY=a=b=", "a=b="},
		{"comments, blanks and CRLF", "# note\r\n\r\nGEMINI_API_KEY=abc\r\n", "abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv, err := withEnvFile(writeEnvFile(t, tt.content), noEnv)
			if err != nil {
				t.Fatal(err)
			}
			if got := getenv("GEMINI_API_KEY"); got != tt.want {
				t.Errorf("GEMINI_API_KEY = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWithEnvFileRealEnvironmentWins(t *testing.T) {
	real := func(string) string { return "from-shell" }
	getenv, err := withEnvFile(writeEnvFile(t, "GEMINI_API_KEY=from-file"), real)
	if err != nil {
		t.Fatal(err)
	}
	if got := getenv("GEMINI_API_KEY"); got != "from-shell" {
		t.Errorf("got %q, want the shell's value", got)
	}
}

func TestWithEnvFileMissingFileIsFine(t *testing.T) {
	getenv, err := withEnvFile(filepath.Join(t.TempDir(), ".env"), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got := getenv("GEMINI_API_KEY"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestWithEnvFileUnreadableFileIsAnError(t *testing.T) {
	if _, err := withEnvFile(t.TempDir(), noEnv); err == nil {
		t.Fatal("want an error when the path is a directory")
	}
}

func TestWithEnvFileBadLineDoesNotLeakItsContent(t *testing.T) {
	_, err := withEnvFile(writeEnvFile(t, "# ok\nsecret-without-a-name"), noEnv)
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v, want it to mention line 2", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error leaks file content: %v", err)
	}
}
