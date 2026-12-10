package sync

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/gemsnote/gemsnote/api"
	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
)

var imageFileIDRe = regexp.MustCompile(`fileId=([a-zA-Z0-9]{24})`)
var serverImageRe = regexp.MustCompile(`(https?://[^\s"']+)/api2/file/getImage\?fileId=([a-zA-Z0-9]{24})`)

func (s *SyncService) syncNotebooks(afterUsn int64, syncInfo *models.SyncInfo) error {
	logrus.Info("Syncing notebooks...")

	currentUsn := afterUsn
	remoteIDs := make(map[string]bool)
	deletedIDs := make(map[string]bool)
	completed := 0

	for {
		notebooks, err := s.api.GetSyncNotebooks(currentUsn, s.maxEntry)
		if err != nil {
			return err
		}

		if len(notebooks) == 0 {
			break
		}

		for _, nb := range notebooks {
			if err := s.api.Context().Err(); err != nil {
				return err
			}
			// Remember explicit deletions separately from objects absent
			// after a database switch. Only the latter are union-merged.
			if afterUsn < 0 && nb.IsDeleted {
				deletedIDs[nb.NotebookID] = true
				continue
			}
			if !nb.IsDeleted {
				remoteIDs[nb.NotebookID] = true
			}
			if err := s.processNotebookSync(nb, syncInfo); err != nil {
				return fmt.Errorf("process remote notebook %s: %w", nb.NotebookID, err)
			}
			completed++
			s.emitItemProgress("notebooks", completed, 0, 20)
		}

		if len(notebooks) > 0 {
			currentUsn = notebooks[len(notebooks)-1].Usn
			if err := s.db.UpdateUserSyncState(s.db.GetCurrentUserID(), map[string]int64{
				"notebook_usn": currentUsn,
			}); err != nil {
				return err
			}
		}

		if len(notebooks) < s.maxEntry {
			break
		}

		time.Sleep(500 * time.Millisecond)
	}
	if afterUsn < 0 {
		logrus.Infof("Full notebook snapshot received: %d", len(remoteIDs))
		if err := s.db.ReconcileFullNotebooks(s.db.GetCurrentUserID(), remoteIDs, deletedIDs); err != nil {
			return err
		}
		if err := s.db.RestoreNotebookParents(s.db.GetCurrentUserID()); err != nil {
			return err
		}
	}

	return nil
}

func (s *SyncService) processNotebookSync(serverNb *models.Notebook, syncInfo *models.SyncInfo) error {
	if err := s.api.Context().Err(); err != nil {
		return err
	}
	if serverNb == nil {
		return nil
	}
	serverNbCopy := *serverNb
	serverNbCopy.UserID = s.db.GetCurrentUserID()
	serverNb = &serverNbCopy
	if err := s.db.SetPrivacy(serverNb.UserID, "notebook", serverNb.NotebookID, serverNb.IsPrivate); err != nil {
		return err
	}
	// Keep parent references local while retaining ServerNotebookID for
	// uploads. The server sends ParentNotebookId values in its own ID space.
	if serverNb.ParentNotebookID != "" {
		if localParent, err := s.db.GetNotebookIDByServerID(serverNb.ParentNotebookID); err == nil && localParent != "" {
			copyNb := *serverNb
			copyNb.ParentNotebookID = localParent
			serverNb = &copyNb
		}
	}
	if serverNb.IsDeleted {
		localID, _ := s.db.GetNotebookIDByServerID(serverNb.NotebookID)
		if localID != "" {
			if err := s.db.ApplyRemoteNotebookDelete(localID); err != nil {
				return err
			}
			syncInfo.Notebook.Deletes = append(syncInfo.Notebook.Deletes, localID)
		}
		return nil
	}

	localNb, err := s.db.GetNotebookByServerID(serverNb.NotebookID)
	if err != nil {
		return err
	}

	if localNb == nil {
		created, err := s.db.AddNotebookForce(serverNb)
		if err != nil {
			return err
		}
		syncInfo.Notebook.Adds = append(syncInfo.Notebook.Adds, created.NotebookID)
		return nil
	}
	// UpdateNotebookForce addresses rows by the local notebook ID. Preserve
	// the remote ID only for lookup and translate the primary key before the
	// local update.
	serverNbCopy = *serverNb
	serverNbCopy.NotebookID = localNb.NotebookID
	serverNb = &serverNbCopy

	if localNb.Usn == serverNb.Usn {
		// USN equality only means the server did not advance its cursor; it
		// does not guarantee that this cache row has the same parent metadata.
		// This matters after switching databases: a server root (empty parent)
		// can still have a stale local self-parent and disappear from the tree.
		if !localNb.IsDirty && (localNb.NumberNotes != serverNb.NumberNotes ||
			localNb.ParentNotebookID != serverNb.ParentNotebookID ||
			localNb.Title != serverNb.Title || localNb.Seq != serverNb.Seq || localNb.IsTrash != serverNb.IsTrash ||
			localNb.LocalIsDelete) {
			return s.db.UpdateNotebookForce(serverNb)
		}
		return nil
	}

	return s.db.UpdateNotebookForce(serverNb)
}

func (s *SyncService) syncNotes(afterUsn int64, syncInfo *models.SyncInfo) error {
	return s.syncNotesMode(afterUsn, syncInfo, false)
}

func (s *SyncService) syncNotesMode(afterUsn int64, syncInfo *models.SyncInfo, withContentSnapshot bool) error {
	if err := s.api.Context().Err(); err != nil {
		return err
	}
	logrus.Info("Syncing notes...")

	currentUsn := afterUsn
	remoteIDs := make(map[string]bool)
	completed := 0

	for {
		pageSize := api.NoteMetadataPageSize
		pageStarted := time.Now()
		var notes []*models.Note
		var err error
		notes, err = s.api.GetSyncNotes(currentUsn, pageSize)

		if err != nil {
			return err
		}
		metadataCursor := currentUsn
		if len(notes) > 0 {
			metadataCursor = notes[len(notes)-1].Usn
		}
		downloadElapsed := time.Since(pageStarted)
		if len(notes) == 0 {
			break
		}
		for start := 0; start < len(notes); start += api.NoteContentBatchSize {
			chunk := notes[start:min(start+api.NoteContentBatchSize, len(notes))]
			needed := []string{}
			for _, note := range chunk {
				if note.IsDeleted || note.IsTrash {
					continue
				}
				local, err := s.db.GetNoteSyncState(note.NoteID)
				if err != nil {
					return err
				}
				if withContentSnapshot || local == nil || local.Usn != note.Usn || local.NeedsBody {
					needed = append(needed, note.NoteID)
				}
			}
			byID := map[string]*models.Note{}
			if len(needed) > 0 {
				started := time.Now()
				bodies, err := s.api.GetNoteContents(needed)
				downloadElapsed += time.Since(started)
				if err != nil {
					return err
				}
				for _, body := range bodies {
					byID[body.NoteID] = body
				}
			}
			for _, meta := range chunk {
				note := meta
				if body := byID[meta.NoteID]; body != nil {
					if body.Usn < meta.Usn {
						return fmt.Errorf("note snapshot version regressed: %s", meta.NoteID)
					}
					note = body
				}
				if err := s.api.Context().Err(); err != nil {
					return err
				}
				if !note.IsDeleted {
					remoteIDs[note.NoteID] = true
				}
				if err := s.processNoteSync(note, syncInfo, false); err != nil {
					return fmt.Errorf("process remote note %s: %w", note.NoteID, err)
				}
				if !withContentSnapshot && !note.IsDeleted && !note.IsTrash && note.Files != nil {
					if err := s.syncAttachmentSet(note); err != nil {
						return err
					}
				}
				if withContentSnapshot {
					if err := s.queueSnapshotFiles(note); err != nil {
						return err
					}
				}
				completed++
				s.emitItemProgress("notes", completed, 0, 40)
			}
		}

		if len(notes) > 0 {
			currentUsn = metadataCursor
			if err := s.db.UpdateUserSyncState(s.db.GetCurrentUserID(), map[string]int64{"note_usn": currentUsn}); err != nil {
				return err
			}
		}
		logrus.Infof("Note sync page: count=%d completed=%d download=%s local=%s", len(notes), completed, downloadElapsed.Round(time.Millisecond), (time.Since(pageStarted) - downloadElapsed).Round(time.Millisecond))

		if len(notes) < pageSize {
			break
		}

		// Snapshot pages already use a small batch size and are processed
		// serially. Avoid adding an artificial delay to every reset-sync page.
		if !withContentSnapshot && afterUsn >= 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if err := s.pruneTrashPayloads(); err != nil {
		return err
	}
	if afterUsn < 0 {
		if err := s.db.PruneDeletedNotebooks(s.db.GetCurrentUserID()); err != nil {
			return err
		}
		logrus.Infof("Full note snapshot received: %d", len(remoteIDs))
		if err := s.db.RequeueMissingDesktopNotes(s.db.GetCurrentUserID(), remoteIDs); err != nil {
			return err
		}
	}

	return nil
}

func (s *SyncService) processNoteSync(serverNote *models.Note, syncInfo *models.SyncInfo, repair ...bool) error {
	if err := s.api.Context().Err(); err != nil {
		return err
	}
	if err := s.db.SetPrivacy(s.db.GetCurrentUserID(), "note", serverNote.NoteID, serverNote.IsPrivate); err != nil {
		return err
	}
	if !serverNote.IsDeleted && !serverNote.IsTrash && !serverNote.ContentPresent && !(len(repair) > 0 && repair[0]) {
		local, err := s.db.GetNoteSyncState(serverNote.NoteID)
		if err != nil {
			return err
		}
		if local != nil && local.Usn == serverNote.Usn && !local.NeedsBody && !local.Deleted {
			if local.Dirty {
				return nil
			}
			if local.NotebookID == "" && serverNote.NotebookID == "" {
				return nil
			}
			nb, err := s.db.GetNotebook(local.NotebookID)
			if err != nil {
				return err
			}
			if nb != nil && !nb.LocalIsDelete && nb.ServerNotebookID == serverNote.NotebookID {
				return nil
			}
		}
	}
	remoteNoteID := serverNote.NoteID
	serverNoteCopy := *serverNote
	serverNoteCopy.UserID = s.db.GetCurrentUserID()
	serverNote = &serverNoteCopy
	if serverNote.IsDeleted {
		localID, err := s.db.GetLocalNoteID(serverNote.NoteID)
		if err != nil {
			return err
		}
		if localID != "" {
			s.deleteNoteFiles(localID)
			if err := s.db.DeleteNoteForce(localID); err != nil {
				return err
			}
			syncInfo.Note.Deletes = append(syncInfo.Note.Deletes, localID)
		}
		return nil
	}
	// Notes received from the server reference notebooks by remote ID. The
	// desktop cache keeps its own local notebook IDs, so translate before any
	// insert/update; otherwise moved notes appear under the wrong notebook and
	// notebook counters no longer match the local note rows.
	if serverNote.NotebookID != "" {
		localNotebookID, err := s.db.GetNotebookIDByServerID(serverNote.NotebookID)
		if err != nil {
			return err
		}
		if serverNote.IsTrash {
			if localNotebookID != "" {
				nb, err := s.db.GetNotebook(localNotebookID)
				if err != nil {
					return err
				}
				if nb != nil && nb.LocalIsDelete && !nb.IsDirty {
					localNotebookID = ""
				}
			}
			copyNote := *serverNote
			copyNote.NotebookID = localNotebookID
			serverNote = &copyNote
		}
		if localNotebookID != "" {
			copyNote := *serverNote
			copyNote.NotebookID = localNotebookID
			serverNote = &copyNote
		}
	}

	localNote, err := s.db.GetNoteByServerID(serverNote.NoteID)
	if err != nil {
		return err
	}
	if localNote == nil {
		// A cache written by an older client may have lost only the remote
		// mapping. Match the identical ID before inserting another local row.
		byLocalID, err := s.db.GetNote(serverNote.NoteID)
		if err != nil {
			return err
		}
		if byLocalID != nil && byLocalID.ServerNoteID == "" {
			if err := s.db.SetServerNoteID(byLocalID.NoteID, serverNote.NoteID); err != nil {
				return err
			}
			byLocalID.ServerNoteID = serverNote.NoteID
			localNote = byLocalID
		} else if byLocalID != nil {
			// Same local ID, different remote object: preserve both notes.
			copyNote := *serverNote
			copyNote.ServerNoteID = serverNote.NoteID
			copyNote.NoteID = utils.ObjectId()
			serverNote = &copyNote
		}
	}

	if serverNote.IsTrash {
		if localNote != nil && (localNote.IsDirty || localNote.ContentIsDirty) {
			return fmt.Errorf("localChangesDuringSync")
		}
		metadata := *serverNote
		metadata.Content = ""
		metadata.ContentPresent = true
		metadata.Files = nil
		if localNote == nil {
			created, err := s.db.AddNoteForce(&metadata)
			if err != nil {
				return err
			}
			if created != nil {
				syncInfo.Note.Adds = append(syncInfo.Note.Adds, created.NoteID)
			}
		} else {
			metadata.NoteID = localNote.NoteID
			// Retain the old payload only until the cache-eviction transaction can
			// identify and remove unshared media safely at the end of this pass.
			metadata.Content = localNote.Content
			if err := s.db.ApplyRemoteNote(localNote, &metadata); err != nil {
				return err
			}
			syncInfo.Note.Updates = append(syncInfo.Note.Updates, localNote.NoteID)
		}
		return nil
	}
	if localNote == nil {
		if !serverNote.ContentPresent {
			content, err := s.api.GetNoteContent(remoteNoteID)
			if err != nil {
				return err
			}
			copyNote := *serverNote
			copyNote.Content, copyNote.ContentPresent = content, true
			serverNote = &copyNote
		}
		if serverNote.ContentPresent {
			copyNote := *serverNote
			copyNote.Content = s.localizeNoteContent(serverNote.Content)
			serverNote = &copyNote
		}
		created, err := s.db.AddNoteForce(serverNote)
		if err != nil {
			return err
		}
		if created != nil {
			syncInfo.Note.Adds = append(syncInfo.Note.Adds, created.NoteID)
			if !serverNote.ContentPresent {
				if err := s.syncNoteContentAndFiles(created); err != nil {
					return err
				}
			}
		}
		return nil
	}
	// Keep the local primary key when updating an existing cached note. The
	// server NoteId is only the mapping key; using it in UPDATE ... WHERE
	// note_id would silently update zero rows and leave moves/content stale.
	serverNoteCopy = *serverNote
	serverNoteCopy.NoteID = localNote.NoteID
	serverNote = &serverNoteCopy
	if !serverNote.IsStarPresent {
		serverNote.IsStar = localNote.IsStar
	}
	if serverNote.NotebookID == "" && !serverNote.IsTrash {
		serverNote.NotebookID = localNote.NotebookID
	}

	// Fetch the body before acknowledging its USN. Full sync also repairs
	// caches whose USN was advanced by older clients without fetching content.
	if !localNote.IsDirty && (localNote.Usn != serverNote.Usn || localNote.InitSync || localNote.Content == "" || (len(repair) > 0 && repair[0])) {
		if !serverNote.ContentPresent {
			content, err := s.api.GetNoteContent(remoteNoteID)
			if err != nil {
				return err
			}
			serverNote.Content = content
		}
		serverNote.Content = s.localizeNoteContent(serverNote.Content)
		serverNote.ContentPresent = true
		if err := s.db.ApplyRemoteNote(localNote, serverNote); err != nil {
			return err
		}
		syncInfo.Note.Updates = append(syncInfo.Note.Updates, localNote.NoteID)
		return nil
	}

	if localNote.Usn == serverNote.Usn {
		if localNote.IsDirty {
			return nil
		}
		if serverNote.NotebookID != "" && localNote.NotebookID != serverNote.NotebookID {
			if err := s.db.SetNoteNotebook(localNote.NoteID, serverNote.NotebookID); err != nil {
				return err
			}
			syncInfo.Note.Updates = append(syncInfo.Note.Updates, localNote.NoteID)
		}
		// Older desktop builds could erase cached content while applying a
		// metadata-only update (for example, changing IsStar). A forced full
		// sync must be able to repair those already-corrupted cache rows.
		if localNote.Content == "" && localNote.ServerNoteID != "" {
			if err := s.syncNoteContentAndFiles(localNote); err != nil {
				return err
			}
		}
		if localNote.LocalIsDelete {
			if err := s.db.UpdateNoteForce(serverNote, false); err != nil {
				return err
			}
		}
		return nil
	}
	if !serverNote.IsStarPresent {
		serverNote.IsStar = localNote.IsStar
	}

	if localNote.IsDirty {
		serverContent, err := s.api.GetNoteContent(remoteNoteID)
		if err != nil {
			return err
		}
		serverNote.Content = s.localizeNoteContent(serverContent)
		serverNote.ContentPresent = true

		if serverNote.Content == localNote.Content {
			// Matching bodies need no conflict copy. Server metadata wins,
			// regardless of local timestamps or metadata-only edits.
			if err := s.db.ApplyRemoteNote(localNote, serverNote); err != nil {
				return err
			}
			syncInfo.Note.Updates = append(syncInfo.Note.Updates, localNote.NoteID)
			return nil
		}

		conflictCopy, err := s.db.CopyNoteForConflict(localNote.NoteID)
		if err != nil {
			return fmt.Errorf("copy conflict note: %w", err)
		}
		if conflictCopy != nil {
			syncInfo.Note.Conflicts = append(syncInfo.Note.Conflicts, &models.SyncConflict{
				Server:       serverNote,
				Local:        localNote,
				ConflictCopy: conflictCopy,
			})
		}
		// The conflict copy owns the local edit. Replace the original row
		// with the current server version so its USN becomes a valid base and
		// the same conflict is not raised forever on every subsequent sync.
		if err := s.db.ApplyRemoteNote(localNote, serverNote); err != nil {
			return err
		}
		syncInfo.Note.Updates = append(syncInfo.Note.Updates, localNote.NoteID)
		return nil
	}

	err = s.db.UpdateNoteForce(serverNote, true)
	if err == nil && (serverNote.InitSync || localNote.Content == "") {
		err = s.syncNoteContentAndFiles(localNote)
	}
	return err
}

func (s *SyncService) syncNoteContentAndFiles(note *models.Note) error {
	if note == nil || note.ServerNoteID == "" {
		return fmt.Errorf("cannot sync note content without a server note ID")
	}

	content, err := s.api.GetNoteContent(note.ServerNoteID)
	if err != nil {
		return fmt.Errorf("get note content %s: %w", note.NoteID, err)
	}

	content = s.localizeNoteContent(content)

	s.downloadContentImages(content)

	return s.db.UpdateNoteContent(note.NoteID, content)
}

func (s *SyncService) localizeNoteContent(content string) string {
	user, _ := s.db.GetActiveUser()
	if user != nil && user.Host != "" {
		return utils.FixNoteContent(content, user.Host, "/api2/file/getImage")
	}
	return content
}

func (s *SyncService) downloadContentImages(content string) {
	if content == "" {
		return
	}

	matches := serverImageRe.FindAllStringSubmatch(content, -1)
	for _, match := range matches {
		if len(match) >= 3 {
			fileID := match[2]
			s.downloadImageFromServer(fileID)
		}
	}

	localMatches := imageFileIDRe.FindAllStringSubmatch(content, -1)
	for _, match := range localMatches {
		if len(match) >= 2 {
			fileID := match[1]
			s.downloadImageFromServer(fileID)
		}
	}
}

func (s *SyncService) downloadImageFromServer(fileID string) {
	img, _ := s.db.GetImage(fileID)
	if img != nil && img.Path != "" {
		return
	}

	img, _ = s.db.GetImageByServerID(fileID)
	if img != nil && img.Path != "" {
		return
	}

	localPath, err := s.api.GetImage(fileID, s.files.GetImageDir())
	if err != nil {
		logrus.Errorf("Download image %s error: %v", fileID, err)
		return
	}

	if localPath == "" {
		return
	}

	s.files.AddImageForce(fileID, localPath)
}

func (s *SyncService) downloadAttachFromServer(serverFileID, noteID string) {
	attach, _ := s.db.GetAttachByServerID(serverFileID)
	if attach != nil && attach.Path != "" {
		return
	}

	localPath, filename, err := s.api.GetAttach(serverFileID, s.files.GetAttachDir())
	if err != nil {
		logrus.Errorf("Download attach %s error: %v", serverFileID, err)
		return
	}

	if localPath == "" {
		return
	}

	userID := s.db.GetCurrentUserID()
	now := time.Now()
	newAttach := &models.Attach{
		ID:           utils.ObjectId(),
		FileID:       utils.ObjectId(),
		ServerFileID: serverFileID,
		NoteID:       noteID,
		UserID:       userID,
		Title:        filename,
		Path:         localPath,
		IsAttach:     true,
		IsDirty:      false,
		CreatedTime:  &now,
	}
	s.db.InsertAttach(newAttach)
}

func (s *SyncService) deleteNoteFiles(noteID string) {
	attachs, err := s.db.GetAttachsByNote(noteID)
	if err == nil {
		for _, att := range attachs {
			if att.Path != "" {
				strings.Contains(att.Path, s.files.GetAttachDir())
			}
			s.db.DeleteAttach(att.FileID)
		}
	}
}

func (s *SyncService) syncImagesAndAttachs(syncInfo *models.SyncInfo) error {
	if err := s.api.Context().Err(); err != nil {
		return err
	}
	logrus.Info("Syncing images and attachments...")

	notes := syncInfo.Note.Adds
	notes = append(notes, syncInfo.Note.Updates...)

	for i, noteID := range notes {
		if err := s.api.Context().Err(); err != nil {
			return err
		}
		note, err := s.db.GetNote(noteID)
		if err != nil || note == nil || note.IsTrash {
			continue
		}

		if note.Content != "" {
			s.downloadContentImages(note.Content)
		}

		if note.Attachs != nil {
			for _, att := range note.Attachs {
				if att.ServerFileID != "" {
					s.downloadAttachFromServer(att.ServerFileID, note.NoteID)
				}
			}
		}

		s.emitItemProgress("images", i+1, len(notes), 85+14*(i+1)/len(notes))
	}

	return nil
}

func (s *SyncService) syncTags(afterUsn int64, syncInfo *models.SyncInfo) error {
	logrus.Info("Syncing tags...")

	currentUsn := afterUsn
	completed := 0

	for {
		tags, err := s.api.GetSyncTags(currentUsn, s.maxEntry)
		if err != nil {
			return err
		}

		if len(tags) == 0 {
			break
		}

		for _, tag := range tags {
			if err := s.api.Context().Err(); err != nil {
				return err
			}
			if err := s.processTagSync(tag, syncInfo); err != nil {
				logrus.Errorf("Process tag error: %v", err)
				continue
			}
			completed++
			s.emitItemProgress("tags", completed, 0, 60)
		}

		if len(tags) > 0 {
			currentUsn = tags[len(tags)-1].Usn
			s.db.UpdateUserSyncState(s.db.GetCurrentUserID(), map[string]int64{"tag_usn": currentUsn})
		}

		if len(tags) < s.maxEntry {
			break
		}

		time.Sleep(500 * time.Millisecond)
	}
	if afterUsn < 0 {
		if err := s.db.CleanupUnusedTags(s.db.GetCurrentUserID()); err != nil {
			return err
		}
	}

	return nil
}

func (s *SyncService) processTagSync(serverTag *models.Tag, syncInfo *models.SyncInfo) error {
	if err := s.api.Context().Err(); err != nil {
		return err
	}
	userID := s.db.GetCurrentUserID()

	if serverTag.LocalIsDelete {
		s.db.DeleteTagForce(serverTag.Tag)
		syncInfo.Tag.Deletes = append(syncInfo.Tag.Deletes, serverTag.Tag)
		return nil
	}

	tag, err := s.db.GetTag(userID, serverTag.Tag)
	if err != nil {
		return err
	}

	if tag == nil {
		_, err := s.db.AddOrUpdateTag(userID, serverTag.Tag, true, serverTag.Usn)
		if err != nil {
			return err
		}
		syncInfo.Tag.Adds = append(syncInfo.Tag.Adds, serverTag.Tag)
		return nil
	}

	return s.db.SetTagNotDirtyAndUsn(serverTag.Tag, serverTag.Usn)
}
