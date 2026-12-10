package sync

import (
	"os"
	"path/filepath"
	"strings"
)

func (s *SyncService) pruneTrashPayloads() error {
	if s.db == nil {
		return nil
	}
	paths, err := s.db.EvictTrashPayloads(s.db.GetCurrentUserID())
	if err != nil {
		return err
	}
	if s.files == nil {
		return nil
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		referenced, err := s.db.CachedPathReferenced(path)
		if err != nil {
			return err
		}
		if referenced {
			continue
		}
		for _, root := range []string{s.files.GetImageDir(), s.files.GetAttachDir()} {
			rel, e := filepath.Rel(root, path)
			if e == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel) {
				if e = os.Remove(path); e != nil && !os.IsNotExist(e) {
					return e
				}
				break
			}
		}
	}
	return nil
}
