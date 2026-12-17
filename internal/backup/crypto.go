package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
)

const (
	dbEntryName      = "mzinbox.db"
	extraFilesPrefix = "files/"
	maxExtractBytes  = 8 << 30 // 8 GiB safety cap against decompression bombs
	maxExtractFiles  = 100000
)

// ErrWrongPassphrase is returned when an archive cannot be decrypted with the
// supplied passphrase.
var ErrWrongPassphrase = errors.New("wrong passphrase or corrupted backup")

// PackAndEncrypt creates a tar.gz archive containing dbPath (as mzinbox.db) and
// any existing directories listed in extraDirs (under files/<basename>/...),
// encrypts it with an age scrypt passphrase recipient, writes it to outPath,
// and returns the encrypted file size and lowercase hex SHA-256 digest.
func PackAndEncrypt(dbPath string, extraDirs []string, outPath, passphrase string, workFactor int) (int64, string, error) {
	if passphrase == "" {
		return 0, "", errors.New("backup passphrase is required")
	}
	recipient, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return 0, "", fmt.Errorf("create scrypt recipient: %w", err)
	}
	if workFactor > 0 {
		recipient.SetWorkFactor(workFactor)
	}

	outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, "", fmt.Errorf("create archive file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = outFile.Close()
			_ = os.Remove(outPath)
		}
	}()

	hasher := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(outFile, hasher)}

	ageW, err := age.Encrypt(cw, recipient)
	if err != nil {
		return 0, "", fmt.Errorf("start age encryption: %w", err)
	}
	gzW, err := gzip.NewWriterLevel(ageW, gzip.DefaultCompression)
	if err != nil {
		return 0, "", fmt.Errorf("start gzip compression: %w", err)
	}
	tw := tar.NewWriter(gzW)

	if err := addFileToTar(tw, dbPath, dbEntryName); err != nil {
		return 0, "", fmt.Errorf("pack database: %w", err)
	}

	for _, dir := range extraDirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		base := filepath.Base(dir)
		if base == "" || base == "." || base == ".." {
			continue
		}
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			entryName := extraFilesPrefix + filepath.ToSlash(filepath.Join(base, rel))
			return addFileToTar(tw, p, entryName)
		})
		if err != nil {
			return 0, "", fmt.Errorf("pack extra dir %s: %w", base, err)
		}
	}

	if err := tw.Close(); err != nil {
		return 0, "", fmt.Errorf("close tar: %w", err)
	}
	if err := gzW.Close(); err != nil {
		return 0, "", fmt.Errorf("close gzip: %w", err)
	}
	if err := ageW.Close(); err != nil {
		return 0, "", fmt.Errorf("finish age encryption: %w", err)
	}
	if err := outFile.Sync(); err != nil {
		return 0, "", fmt.Errorf("sync archive: %w", err)
	}
	if err := outFile.Close(); err != nil {
		return 0, "", fmt.Errorf("close archive: %w", err)
	}
	cleanup = false
	return cw.n, hex.EncodeToString(hasher.Sum(nil)), nil
}

func addFileToTar(tw *tar.Writer, srcPath, entryName string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    entryName,
		Mode:    0o600,
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// DecryptAndExtract decrypts an age scrypt .tar.gz.age archive into dstDir and
// returns the extracted SQLite DB path and optional extra files root directory.
func DecryptAndExtract(inPath, dstDir, passphrase string) (extractedDB, extraFilesDir string, err error) {
	if passphrase == "" {
		return "", "", ErrWrongPassphrase
	}
	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return "", "", fmt.Errorf("create scrypt identity: %w", err)
	}

	inFile, err := os.Open(inPath)
	if err != nil {
		return "", "", fmt.Errorf("open backup archive: %w", err)
	}
	defer inFile.Close()

	decR, err := age.Decrypt(inFile, id)
	if err != nil {
		var noMatch *age.NoIdentityMatchError
		if errors.As(err, &noMatch) {
			return "", "", ErrWrongPassphrase
		}
		return "", "", fmt.Errorf("decrypt backup: %w", err)
	}
	gzR, err := gzip.NewReader(decR)
	if err != nil {
		return "", "", fmt.Errorf("read gzip stream: %w", err)
	}
	defer gzR.Close()

	tr := tar.NewReader(gzR)
	var totalBytes int64
	var fileCount int

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", "", fmt.Errorf("read tar entry: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && hdr.Typeflag != tar.TypeDir {
			return "", "", fmt.Errorf("unsupported archive entry type for %q", hdr.Name)
		}
		clean := filepath.Clean(filepath.FromSlash(hdr.Name))
		if clean == "." || clean == "" {
			continue
		}
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") || strings.Contains(clean, string(filepath.Separator)+"..") {
			return "", "", fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}

		fileCount++
		if fileCount > maxExtractFiles {
			return "", "", errors.New("backup archive has too many files")
		}
		if hdr.Size < 0 || totalBytes+hdr.Size > maxExtractBytes {
			return "", "", errors.New("backup archive exceeds maximum extraction size")
		}

		target := filepath.Join(dstDir, clean)
		relCheck, err := filepath.Rel(dstDir, target)
		if err != nil || strings.HasPrefix(relCheck, "..") {
			return "", "", fmt.Errorf("unsafe target path %q", hdr.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return "", "", err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return "", "", err
		}
		n, err := io.Copy(out, io.LimitReader(tr, maxExtractBytes-totalBytes+1))
		closeErr := out.Close()
		if err != nil {
			return "", "", fmt.Errorf("extract %q: %w", hdr.Name, err)
		}
		if closeErr != nil {
			return "", "", closeErr
		}
		totalBytes += n
		if totalBytes > maxExtractBytes {
			return "", "", errors.New("backup archive exceeds maximum extraction size")
		}
		if clean == dbEntryName {
			extractedDB = target
		}
		if strings.HasPrefix(filepath.ToSlash(clean), extraFilesPrefix) {
			extraFilesDir = filepath.Join(dstDir, "files")
		}
	}

	if extractedDB == "" {
		return "", "", errors.New("backup archive does not contain mzinbox.db")
	}
	return extractedDB, extraFilesDir, nil
}

// FileSHA256 returns the lowercase hex SHA-256 digest and byte size of path.
func FileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
