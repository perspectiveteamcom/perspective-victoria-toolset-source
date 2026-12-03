package wizard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFreshRuntimeRollback(t *testing.T) {
	for _, edited := range []bool{false, true} {
		state := t.TempDir()
		tx, err := newTransaction(state)
		if err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(state, "agent", "php-runtime")
		if err = tx.mkdir(root); err != nil {
			t.Fatal(err)
		}
		runtime := filepath.Join(root, "otel")
		if err = os.Mkdir(runtime, 0755); err != nil {
			t.Fatal(err)
		}
		ext := filepath.Join(runtime, "extension.so")
		if err = os.WriteFile(ext, []byte("installer-owned"), 0644); err != nil {
			t.Fatal(err)
		}
		if err = tx.createdRuntime(runtime); err != nil {
			t.Fatal(err)
		}
		if edited {
			if err = os.WriteFile(ext, []byte("operator edit"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		err = tx.restore()
		if edited {
			b, e := os.ReadFile(ext)
			if err == nil || e != nil || string(b) != "operator edit" {
				t.Fatal("lost independent change")
			}
		} else if err != nil || present(root) {
			t.Fatal("failed to clear newly staged tree", err)
		}
	}
}
