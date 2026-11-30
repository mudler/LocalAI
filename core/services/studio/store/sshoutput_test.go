package store_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

const firstOutput = "0123456789abcdef0123456789abcdef-stdout.txt"
const failedOutput = "1123456789abcdef0123456789abcdef-stdout.txt"

func TestOutputPublicationHelper(t *testing.T) {
	path := os.Getenv("LOCALAI_TEST_OUTPUT_DB")
	if path == "" {
		return
	}
	db, err := auth.OpenSQLiteFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.NewGORM(db)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("ready")
	if !bufio.NewScanner(os.Stdin).Scan() {
		t.Fatal("parent did not release publisher")
	}
	if err = s.PutOutput(context.Background(), "owner", "chat", failedOutput, []byte("verified"), 64); err == nil {
		t.Fatal("published after deletion")
	}
}
func TestOutputDeleteAcrossProcesses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "db")
	db, err := auth.OpenSQLiteFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.NewGORM(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateChat(ctx, session.ChatRecord{ID: "chat", Principal: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err = s.PutOutput(ctx, "owner", "chat", firstOutput, []byte("verified"), 64); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOutputPublicationHelper$")
	cmd.Env = append(os.Environ(), "LOCALAI_TEST_OUTPUT_DB="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	scan := bufio.NewScanner(stdout)
	for scan.Scan() && scan.Text() != "ready" {
	}
	if scan.Text() != "ready" {
		t.Fatal("publisher did not open its own database")
	}
	if err = s.DeleteChat(ctx, "owner", "chat"); err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Fprintln(stdin, "publish"); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err = db.Table("studio_command_outputs").Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("retained %d rows: %v", n, err)
	}
}
func TestOutputFailedCommitPreservesIdenticalContent(t *testing.T) {
	ctx := context.Background()
	db, err := auth.OpenSQLiteFile(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.NewGORM(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateChat(ctx, session.ChatRecord{ID: "chat", Principal: "owner"}); err != nil {
		t.Fatal(err)
	}
	data := []byte("same private bytes")
	if err = s.PutOutput(ctx, "owner", "chat", firstOutput, data, 64); err != nil {
		t.Fatal(err)
	}
	// Fail after INSERT, at COMMIT, using a deferred SQLite foreign key.
	for _, sql := range []string{"CREATE TABLE output_parent (id INTEGER PRIMARY KEY)", "CREATE TABLE output_child (parent INTEGER REFERENCES output_parent(id) DEFERRABLE INITIALLY DEFERRED)", "CREATE TRIGGER reject_output AFTER INSERT ON studio_command_outputs BEGIN INSERT INTO output_child VALUES(77); END"} {
		if err = db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	if err = db.Exec("PRAGMA foreign_keys=ON").Error; err != nil {
		t.Fatal(err)
	}
	if err = s.PutOutput(ctx, "owner", "chat", failedOutput, data, 64); err == nil {
		t.Fatal("commit succeeded")
	}
	got, err := s.ReadOutput(ctx, "owner", "chat", firstOutput)
	if err != nil || string(got) != string(data) {
		t.Fatalf("prior content lost: %v", err)
	}
	var n int64
	if err = db.Table("studio_command_outputs").Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("unexpected rows: %d %v", n, err)
	}
}
