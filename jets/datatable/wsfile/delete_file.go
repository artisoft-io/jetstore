package wsfile

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/artisoft-io/jetstore/jets/dbutils"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DeletedStatus is the workspace_changes.status of a file deleted in the IDE:
// the row says the file is not to exist, and every start removes it
// (SyncWorkspaceFiles, jets/workspace) rather than writing the row's content.
// Since release 4.1.26.
//
// **Until then a delete was an empty override**, written like a save of an
// empty file, so the next start wrote the file back empty, a commit pushed it
// emptied rather than deleted, and a name with no file on disk was recorded
// all the same and came back as a new empty file.
//
// **The row's data is the file as it was just before the delete**, so that an
// image from before release 4.1.26, which knows nothing of this status and
// writes every row's content at its start, puts the file back as it was
// rather than empty: the delete is undone there, nothing is lost, and the
// Workspace Changes list still shows the row as deleted. A save of the file
// clears the status, in either image (dbutils.FileDbObject.WriteObject), so
// that re-creating a deleted file makes it a file again.
const DeletedStatus = "deleted"

// IsDeletion says whether a workspace_changes row of status status records a
// deletion (DeletedStatus) rather than a content.
func IsDeletion(status string) bool {
	return status == DeletedStatus
}

// ErrNoSuchFile is returned, wrapped, when a delete names a file the
// workspace does not have.
var ErrNoSuchFile = errors.New("the workspace has no such file")

// DeleteContent deletes the workspace file fileName from the IDE: from the
// local workspace, then from what every start applies, so that it stays
// deleted across a start (DeletedStatus). userEmail is who deleted it, as in
// SaveContent.
//
//   - **The file is removed first, and a file that is not there records
//     nothing** (ErrNoSuchFile). Until release 4.1.26 the delete wrote the
//     empty override before removing anything, which created the file it was
//     about to remove, so a name with no file answered success and recorded an
//     override that made the file at the next start.
//   - **A file added since the stash was taken** (addedSinceStash) has its row
//     deleted, as a revert of the add does, and its folders with it while they
//     are empty (removeAddedFolders): the image does not carry it, so with no
//     row a start leaves it absent, and the Workspace Changes list is left as
//     it was before the add.
//   - **Any other file**, one the image carries or one in a workspace with no
//     stash, is recorded as deleted: its row, made or replaced, carries
//     DeletedStatus and the file's last content.
//
// A failure to record the delete puts the file back as it was, so that the
// disk and what the next start applies do not disagree, and is returned.
func DeleteContent(dbpool *pgxpool.Pool, workspaceName, fileName, userEmail string) error {
	// Confine the path to the workspace dir before touching anything (CWE-73)
	workspaceName, path, err := resolveWorkspacePath(workspaceName, fileName)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("cannot delete %s: %w", fileName, ErrNoSuchFile)
	case err != nil:
		return fmt.Errorf("cannot delete %s: %w", fileName, err)
	case !info.Mode().IsRegular():
		return fmt.Errorf("cannot delete %s: it is not a file", fileName)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("cannot delete %s: while reading it: %w", fileName, err)
	}
	added, err := addedSinceStash(workspaceName, fileName)
	if err != nil {
		return fmt.Errorf("cannot delete %s: %w", fileName, err)
	}
	if err = os.Remove(path); err != nil {
		return fmt.Errorf("cannot delete %s: while removing it: %w", fileName, err)
	}
	// putBack restores the removed file when the delete cannot be recorded.
	putBack := func(cause error) error {
		if werr := os.WriteFile(path, content, info.Mode().Perm()); werr != nil {
			log.Printf("While putting back %s after a failed delete: %v", fileName, werr)
			return fmt.Errorf("%w; the file is removed and could not be put back (%v), so the next start restores it",
				cause, werr)
		}
		return cause
	}
	if added {
		_, err = dbpool.Exec(context.Background(),
			"DELETE FROM jetsapi.workspace_changes WHERE workspace_name = $1 AND file_name = $2",
			workspaceName, fileName)
		if err != nil {
			return putBack(fmt.Errorf("cannot delete %s: while deleting its row in workspace_changes: %v", fileName, err))
		}
		log.Printf("Deleted %s: added since the stash was taken, its change row deleted", fileName)
		removeAddedFolders(workspaceName, fileName)
		return nil
	}
	fo := dbutils.FileDbObject{
		WorkspaceName: workspaceName,
		FileName:      fileName,
		ContentType:   overrideContentType(fileName),
		Status:        DeletedStatus,
		UserEmail:     changeAuthor(userEmail),
	}
	if _, err = fo.WriteObject(dbpool, content); err != nil {
		return putBack(fmt.Errorf("cannot delete %s: while recording the delete in database: %v", fileName, err))
	}
	log.Printf("Deleted %s, recorded as deleted in workspace_changes", fileName)
	return nil
}
