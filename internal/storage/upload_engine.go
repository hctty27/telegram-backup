package storage

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/hctty27/telegram-backup/internal/monitor"
)

type UploadEngine string

const (
	UploadEngineNative UploadEngine = "native"
	UploadEngineRclone UploadEngine = "rclone"
)

// ParseUploadEngine validates the process-wide Google Drive upload engine.
// An empty value preserves the native default for existing deployments.
func ParseUploadEngine(raw string) (UploadEngine, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(UploadEngineNative):
		return UploadEngineNative, nil
	case string(UploadEngineRclone):
		return UploadEngineRclone, nil
	default:
		return "", fmt.Errorf("invalid TGB_UPLOAD_ENGINE: %q (use native or rclone)", raw)
	}
}

func (m *Managed) uploadDriveRclone(ctx context.Context, p preparedUpload) (Verified, error) {
	if !utf8.ValidString(p.key) {
		return Verified{}, errors.New("invalid UTF-8 Drive destination")
	}

	monitor.SetPhase(ctx, monitor.WaitingStorage)
	release, err := m.drivePaths.lock(ctx, p.remote, p.key)
	if err != nil {
		return Verified{}, err
	}
	defer release()

	monitor.SetPhase(ctx, monitor.CheckingRemote)
	d := m.newManagedDrive(p.remote)
	existing, err := m.validateRcloneTarget(ctx, d, p)
	if err != nil {
		return Verified{}, err
	}

	var result Verified
	err = m.withRemote(ctx, p.remote, func(r *Rclone) error {
		if existing {
			monitor.SetPhase(ctx, monitor.Verifying)
		} else {
			monitor.SetPhase(ctx, monitor.Uploading)
		}
		var uploadErr error
		result, uploadErr = r.uploadPrepared(ctx, p)
		return uploadErr
	})
	if err != nil {
		return Verified{}, err
	}
	monitor.SetPhase(ctx, monitor.Verifying)
	return result, nil
}

// validateRcloneTarget prevents rclone from bypassing a Drive object ID
// reserved by the native uploader. A matching, already-created native object
// is safe: rclone still performs its immutable content verification. A
// reserved ID that is not visible must be resumed by native instead.
func (m *Managed) validateRcloneTarget(ctx context.Context, d *driveHTTP, p preparedUpload) (bool, error) {
	remoteID, root, err := m.nativeRoot(ctx, p.remote)
	if err != nil {
		return false, err
	}
	// Match native's namespace gate so concurrent uploads cannot race while
	// resolving or creating a shared parent directory.
	release, err := m.lock(ctx, "\x00namespace:"+p.remote)
	if err != nil {
		return false, err
	}
	defer release()

	rootObject, err := d.get(ctx, root)
	if err != nil {
		return false, err
	}
	if !validDriveID(rootObject.ID) || rootObject.Trashed || rootObject.MIME != driveFolderMIME ||
		(root != "root" && rootObject.ID != root) {
		return false, errors.New("Drive root identity mismatch")
	}

	parent := rootObject.ID
	components := strings.Split(p.key, "/")
	for _, name := range components[:len(components)-1] {
		intentID, err := m.driveIntent(ctx, remoteID, parent, name, "folder")
		if err != nil {
			return false, err
		}
		matches, err := d.find(ctx, parent, name)
		if err != nil {
			return false, err
		}
		create, err := rcloneFolderNeedsCreate(intentID, matches)
		if err != nil {
			return false, err
		}
		if create {
			// Create missing parents through the native API so their IDs are
			// persisted before the rclone file transfer begins. Unrelated
			// completed native file intents must not block new directories.
			parent, err = m.resolveDriveFolder(ctx, d, remoteID, parent, name)
			if err != nil {
				return false, err
			}
			continue
		}
		if !folderMatches(matches[0], parent, name, intentID) {
			return false, errors.New("Drive parent folder conflicts with persisted intent")
		}
		parent = matches[0].ID
	}

	name := path.Base(p.key)
	intentID, err := m.driveIntent(ctx, remoteID, parent, name, "file")
	if err != nil {
		return false, err
	}
	matches, err := d.find(ctx, parent, name)
	if err != nil {
		return false, err
	}
	if err := validateRcloneIntent(intentID, "file", matches); err != nil {
		return false, err
	}
	return len(matches) == 1, nil
}

// rcloneFolderNeedsCreate identifies a genuinely new parent directory.
// A missing folder with an existing native reservation is not safe to replace;
// a missing folder with no reservation can be created by resolveDriveFolder.
func rcloneFolderNeedsCreate(intentID string, matches []driveObject) (bool, error) {
	if err := validateRcloneIntent(intentID, "folder", matches); err != nil {
		return false, err
	}
	return len(matches) == 0, nil
}

// validateRcloneIntent permits a new destination with no native intent, or an
// existing object whose ID matches the native reservation. It rejects
// ambiguous paths, mismatched IDs and reserved-but-missing objects.
func validateRcloneIntent(intentID, kind string, matches []driveObject) error {
	if len(matches) > 1 {
		return fmt.Errorf("ambiguous Drive %s destination; refusing rclone upload", kind)
	}
	if len(matches) == 0 {
		if intentID != "" {
			return fmt.Errorf("Drive %s has a reserved native object ID that is not visible; use native engine to resume safely", kind)
		}
		return nil
	}
	if !validDriveID(matches[0].ID) {
		return fmt.Errorf("invalid Drive %s object ID", kind)
	}
	if intentID != "" && matches[0].ID != intentID {
		return fmt.Errorf("Drive %s object ID conflicts with native intent; refusing rclone upload", kind)
	}
	return nil
}
