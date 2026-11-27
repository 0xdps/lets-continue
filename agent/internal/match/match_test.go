package match

import "testing"

func TestExcludeGlobs(t *testing.T) {
	globs := []string{"**/.env", "**/.env.*", "**/secrets/**", "**/*credentials*"}
	if !Any("/work/app/.env", globs) {
		t.Fatal(".env")
	}
	if !Any("/work/app/.env.local", globs) {
		t.Fatal(".env.local")
	}
	if !Any("/work/app/secrets/keys.txt", globs) {
		t.Fatal("secrets")
	}
	if !Any("/work/app/aws-credentials.json", globs) {
		t.Fatal("credentials")
	}
	if Any("/work/app/main.go", globs) {
		t.Fatal("main.go should not match")
	}
}
