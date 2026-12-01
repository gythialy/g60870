package buildinfo

import "testing"

func TestVersionNotSet(t *testing.T) {
	if Version == "" {
		t.Fatal("Version must have a default value")
	}
}
