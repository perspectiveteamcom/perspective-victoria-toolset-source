package tenant

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"victoria/internal/checkout"
)

func token() (string, error) {
	var data [32]byte
	_, err := rand.Read(data[:])
	return base64.RawURLEncoding.EncodeToString(data[:]), err
}

func locked(action func(string) error) error {
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	directory := filepath.Join(root, "secrets")
	if err = os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(directory, "tenant.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return action(root)
}

func jsonBytes(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	return append(data, '\n'), err
}

// Link the completed private file into place without replacing a concurrent creator.
func create(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tenant-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Link(file.Name(), path)
}

func replaceContents(path string, data []byte) error {
	// vmauth's file bind mount must keep the same inode across reloads.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Sync(), file.Close())
}

func saveAuth(path, kind string, before, after []byte) error {
	backup := filepath.Join(filepath.Dir(path), fmt.Sprintf("auth-before-%s%d.json", kind, time.Now().UnixNano()))
	if err := create(backup, before); err != nil {
		return err
	}
	if err := replaceContents(path, after); err != nil {
		return errors.Join(err, replaceContents(path, before))
	}
	return nil
}
