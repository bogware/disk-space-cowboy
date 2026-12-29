package plan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// linkOver replaces a.Path with a hard link to a.Keep. Both must still be
// as planned and identical byte for byte, checked now rather than trusted
// from the duplicate search: once linked, the duplicate's own bytes are
// gone. The link is made beside the file and renamed over it, so the path
// always holds one complete copy.
func linkOver(ctx context.Context, a Action) error {
	kinfo, err := os.Lstat(a.Keep)
	if err != nil {
		return fmt.Errorf("the copy being kept (%s) is gone; re-plan", a.Keep)
	}
	if fp := a.KeepPrint; fp != nil && (kinfo.Size() != fp.Size || !kinfo.ModTime().Equal(fp.ModTime)) {
		return fmt.Errorf("the copy being kept (%s) changed: %w", a.Keep, ErrChanged)
	}
	same, err := sameContent(ctx, a.Path, a.Keep)
	if err != nil {
		return err
	}
	if !same {
		return fmt.Errorf("%s no longer matches %s byte for byte: %w", a.Path, a.Keep, ErrChanged)
	}
	tmp := a.Path + ".dscowboy-link"
	if err := os.Link(a.Keep, tmp); err != nil {
		return fmt.Errorf("making the link: %w", err)
	}
	if info, err := os.Lstat(a.Path); err == nil && info.Mode().Perm()&0o200 == 0 {
		// Windows won't replace a read-only file.
		_ = os.Chmod(a.Path, info.Mode().Perm()|0o200)
	}
	if err := os.Rename(tmp, a.Path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replacing the copy: %w", err)
	}
	return nil
}

// sameContent compares two files byte for byte.
func sameContent(ctx context.Context, a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	const chunk = 4 << 20
	ba, bb := make([]byte, chunk), make([]byte, chunk)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		na, ea := io.ReadFull(fa, ba)
		nb, eb := io.ReadFull(fb, bb)
		if na != nb || !bytes.Equal(ba[:na], bb[:nb]) {
			return false, nil
		}
		aEnd := errors.Is(ea, io.EOF) || errors.Is(ea, io.ErrUnexpectedEOF)
		bEnd := errors.Is(eb, io.EOF) || errors.Is(eb, io.ErrUnexpectedEOF)
		switch {
		case ea != nil && !aEnd:
			return false, ea
		case eb != nil && !bEnd:
			return false, eb
		case aEnd || bEnd:
			return aEnd == bEnd, nil
		}
	}
}
