package httpapi

import (
	"bytes"
	"fmt"
	"io"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/manager"
)

// Backup and restore over HTTP.
//
// The download is a POST rather than a GET because it carries the passphrase,
// and the archive is built in memory first: a failure halfway through a stream
// would hand the operator a truncated file that looks like a backup.

// backupLimit is the largest upload a restore will accept; the manager applies
// the same cap again, since the handler is not the only way in.
const backupLimit = 32 << 20

func (h *Handlers) downloadBackup(c fiber.Ctx) error {
	var req api.BackupRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}

	var buf bytes.Buffer
	if err := h.mgr.WriteBackup(&buf, req.Passphrase); err != nil {
		return fail(c, err)
	}

	name := fmt.Sprintf("amneziawg-ui-%s.backup", time.Now().UTC().Format("20060102-1504"))
	c.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	c.Set("Content-Type", "application/octet-stream")
	return c.Send(buf.Bytes())
}

func (h *Handlers) restoreBackup(c fiber.Ctx) error {
	upload, err := c.FormFile("file")
	if err != nil {
		return fail(c, fmt.Errorf("%w: choose the backup file to restore", manager.ErrInvalid))
	}
	if upload.Size <= 0 || upload.Size > backupLimit {
		return fail(c, fmt.Errorf("%w: the file must be between 1 byte and %d MB", manager.ErrInvalid, backupLimit>>20))
	}

	file, err := upload.Open()
	if err != nil {
		return fail(c, fmt.Errorf("reading the upload: %w", err))
	}
	defer file.Close()

	result, err := h.mgr.Restore(io.LimitReader(file, backupLimit), c.FormValue("passphrase"))
	if err != nil {
		return fail(c, err)
	}
	// The restore has replaced users.json (or removed it, for a backup made
	// before managed accounts existed). Reload now so the next request
	// already sees the restored account table instead of waiting for the
	// store's refresh interval.
	if h.accounts != nil {
		if err := h.accounts.Reload(); err != nil {
			return fail(c, fmt.Errorf("the backup was restored, but its account table could not be loaded: %w", err))
		}
	}
	// A restore may bring back an old admin.hash or users.json; rotating the
	// session signing secret ends every cookie issued before it.
	if h.guard != nil {
		if err := h.guard.RotateSessionKey(); err != nil {
			return fail(c, fmt.Errorf("the backup was restored, but the session key could not be rotated: %w", err))
		}
	}
	return c.JSON(result)
}
