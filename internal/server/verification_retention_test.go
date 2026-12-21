package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateVerificationSnapshotPathSkipsMissingAndRejectsNonDirectories(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "snapshot")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(directory, link); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name  string
		path  string
		owned bool
	}{
		{name: "missing", path: filepath.Join(root, "gone")},
		{name: "regular file", path: file},
		{name: "symlink", path: link},
		{name: "private directory", path: directory, owned: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			owned, err := privateVerificationSnapshotPath(test.path)
			if err != nil || owned != test.owned {
				t.Fatalf("ownership = %v, %v; want %v, nil", owned, err, test.owned)
			}
		})
	}
}
