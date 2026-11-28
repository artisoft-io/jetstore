package wsfile

// A file deleted in the IDE stays deleted across a start, since release 4.1.26
// (DeleteContent, DeletedStatus). Until then a delete was an empty override,
// which every start wrote back as an empty file. These tests need PostgreSQL
// (JETS_TEST_DSN, revertDB in delete_changes_test.go); what a start does with
// the row is jets/workspace's test (TestSyncRemovesAFileDeletedInTheIde).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// changeRow is the workspace_changes row of fileName: its status and data, or
// ok false when there is none.
func changeRow(t *testing.T, pool *pgxpool.Pool, fileName string) (status, data string, ok bool) {
	t.Helper()
	err := pool.QueryRow(context.Background(),
		"SELECT status, convert_from(data, 'UTF8') FROM jetsapi.workspace_changes WHERE file_name = $1",
		fileName).Scan(&status, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return status, data, true
}

// A file the image carries (the stash holds it) is removed and recorded as
// deleted, with its last content: the image's, or the user's edit. A save
// afterwards makes it a file again.
func TestDeleteContentRecordsTheDeletionOfAFileTheImageCarries(t *testing.T) {
	pool := changesDB(t)
	ws, file := stashScenario(t, "pristine")
	const name = "process_config/a_config.json"
	if err := StashFiles(ws); err != nil {
		t.Fatal(err)
	}

	if err := DeleteContent(pool, ws, name, "ke@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("stat after the delete: %v, want the file removed", err)
	}
	if status, data, ok := changeRow(t, pool, name); !ok || status != DeletedStatus || data != "pristine" {
		t.Errorf("row (%q, %q, %v), want (%q, %q)", status, data, ok, DeletedStatus, "pristine")
	}

	// Saved again: a file, and its row an override of its content.
	if err := SaveContent(pool, ws, name, "edited", "ke@example.com"); err != nil {
		t.Fatal(err)
	}
	if status, data, _ := changeRow(t, pool, name); status != "" || data != "edited" {
		t.Errorf("row after the save (%q, %q), want (\"\", \"edited\")", status, data)
	}
	if got := read(t, file); got != "edited" {
		t.Errorf("file after the save %q, want edited", got)
	}

	// An edited file deleted: the row keeps the edit as its content.
	if err := DeleteContent(pool, ws, name, "ke@example.com"); err != nil {
		t.Fatal(err)
	}
	if status, data, _ := changeRow(t, pool, name); status != DeletedStatus || data != "edited" {
		t.Errorf("row (%q, %q), want (%q, \"edited\")", status, data, DeletedStatus)
	}

	// Reverted from Workspace Changes: the stash's copy is back and the row goes.
	if err := DeleteFileChange(pool, ws, name); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file); got != "pristine" {
		t.Errorf("file after the revert %q, want pristine", got)
	}
	if _, _, ok := changeRow(t, pool, name); ok {
		t.Error("the row is still there after the revert")
	}
}

// A workspace with no stash records the deletion too: whether the image
// carries the file is unknown, so it is not left to the image.
func TestDeleteContentRecordsTheDeletionWithNoStash(t *testing.T) {
	pool := changesDB(t)
	ws, file := stashScenario(t, "pristine")
	const name = "process_config/a_config.json"
	if err := DeleteContent(pool, ws, name, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("stat after the delete: %v, want the file removed", err)
	}
	if status, _, ok := changeRow(t, pool, name); !ok || status != DeletedStatus {
		t.Errorf("row (%q, %v), want %q", status, ok, DeletedStatus)
	}
}

// A file added since the stash was taken is deleted as its revert deletes it:
// the file, its row and its folders while they are empty.
func TestDeleteContentOfAnAddedFileDeletesItsRow(t *testing.T) {
	pool := changesDB(t)
	ws, file := stashScenario(t, "pristine")
	if err := StashFiles(ws); err != nil {
		t.Fatal(err)
	}
	const name = "process_config/added/new.json"
	if err := SaveContent(pool, ws, name, "{}", "ke@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteContent(pool, ws, name, "ke@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := changeRow(t, pool, name); ok {
		t.Error("the added file's row is still there")
	}
	added := filepath.Join(filepath.Dir(file), "added")
	if _, err := os.Stat(added); !os.IsNotExist(err) {
		t.Errorf("the folder added with the file: %v, want it removed", err)
	}
	if got := read(t, file); got != "pristine" {
		t.Errorf("another file of the folder changed: %q", got)
	}
}

// A name with no file, or naming a folder, records nothing and changes nothing.
func TestDeleteContentOfAFileThatIsNotThereRecordsNothing(t *testing.T) {
	pool := changesDB(t)
	ws, _ := stashScenario(t, "pristine")
	for _, name := range []string{"process_config/missing.json", "process_config"} {
		err := DeleteContent(pool, ws, name, "ke@example.com")
		if err == nil {
			t.Errorf("%s: deleted, want it refused", name)
		}
		if _, _, ok := changeRow(t, pool, name); ok {
			t.Errorf("%s: a row was recorded", name)
		}
	}
	if err := DeleteContent(pool, ws, "process_config/missing.json", ""); !errors.Is(err, ErrNoSuchFile) {
		t.Errorf("error %v, want ErrNoSuchFile", err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("WORKSPACES_HOME"), ws, "process_config", "missing.json")); !os.IsNotExist(err) {
		t.Errorf("stat: %v, want no file made", err)
	}
}

// When the deletion cannot be recorded the file is put back as it was, so that
// the disk and what the next start applies agree.
func TestDeleteContentPutsTheFileBackWhenTheRecordFails(t *testing.T) {
	pool := revertDB(t) // a workspace_changes with none of the columns a record writes
	ws, file := stashScenario(t, "pristine")
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err := DeleteContent(pool, ws, "process_config/a_config.json", ""); err == nil {
		t.Fatal("the delete succeeded with nowhere to record it")
	}
	if got := read(t, file); got != "pristine" {
		t.Errorf("file %q, want it put back as pristine", got)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
}

// A start's check of the overrides of JetStore-owned assets leaves a deletion
// of one alone: its status is what makes it a deletion.
func TestCheckOverrideBasesLeavesADeletionAlone(t *testing.T) {
	pool := overrideBaseDB(t)
	home := t.TempDir()
	t.Setenv("WORKSPACES_HOME", home)
	const ws = "test_ws"
	installFlow(t, home, ws, "v1")
	if err := SaveContent(pool, ws, ownedFile, "edited", "ke@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteContent(pool, ws, ownedFile, "ke@example.com"); err != nil {
		t.Fatal(err)
	}
	installFlow(t, home, ws, "v2")
	assets, err := CheckOverrideBases(pool, ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 0 {
		t.Errorf("CheckOverrideBases = %+v, want no override", assets)
	}
	if got := changeStatus(t, pool, ownedFile); got != DeletedStatus {
		t.Errorf("status %q, want %q", got, DeletedStatus)
	}
}
