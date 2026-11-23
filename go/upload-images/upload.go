package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"

	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	tmtypes "github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// s3API is the subset of *s3.Client the tool uses: what the transfer
// manager needs, plus copy and delete.
type s3API interface {
	transfermanager.S3APIClient
	CopyObject(context.Context, *s3.CopyObjectInput, ...func(*s3.Options)) (*s3.CopyObjectOutput, error)
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

// Action is what was (or, in a dry run, would be) done for one file and
// target.
type Action string

const (
	// ActionUpload: no object had the key, so the file was uploaded.
	ActionUpload Action = "upload"
	// ActionSkipIdentical: an object with exactly the key and the same
	// bytes already exists.
	ActionSkipIdentical Action = "skip-identical"
	// ActionBackupAndReplace: an object with exactly the key but other
	// bytes was copied to its backup key, then overwritten.
	ActionBackupAndReplace Action = "backup-and-replace"
	// ActionRenameVariant: an object whose key differs from the target
	// key only in case was renamed to its backup key (copied, then
	// deleted) and the file uploaded at the target key.
	ActionRenameVariant Action = "rename-variant-and-upload"
	// ActionSkipNoMatch: the local file isn't an image to upload.
	ActionSkipNoMatch Action = "skip-no-match"
	// ActionCancelled: the access upload was not attempted because the
	// preservation upload failed.
	ActionCancelled Action = "cancelled"
	// ActionFail: the file failed before anything was written; see the
	// result's error. A file that fails part-way through its writes keeps
	// its intended action, and Steps shows how far it got.
	ActionFail Action = "fail"
)

// Step is a write recorded in Result.Steps.
type Step string

// Steps, in the order they are done.
const (
	StepBackup        Step = "backup"
	StepUpload        Step = "upload"
	StepDeleteVariant Step = "delete-variant"
	StepDDB           Step = "ddb"
)

// Result is one row of the report.
type Result struct {
	LocalPath string
	Bucket    string
	Key       string
	Action    Action
	BackupKey string
	// ReplacedKey is the existing object that was backed up: Key for
	// backup-and-replace, the case variant for rename-variant-and-upload.
	ReplacedKey string
	// ReplacedMD5 is the hex MD5 of the object at ReplacedKey, which is
	// also what the backup holds.
	ReplacedMD5 string
	// BackupCreated is true if this run made the backup at BackupKey,
	// false if it reused one from an earlier run.
	BackupCreated bool
	// UploadedMD5 is the hex MD5 of the bytes put at Key.
	UploadedMD5 string
	// DDBAction, OldThumbnailPath and NewThumbnailPath are set on access
	// rows whose record was checked.
	DDBAction        DDBAction
	OldThumbnailPath string
	NewThumbnailPath string
	// OldThumbnailState is how thumbnail_path was held before: missing,
	// null or string. OldUpdatedAt is updatedAt before the update.
	OldThumbnailState string
	OldUpdatedAt      string
	// NewUpdatedAt is the updatedAt this run wrote.
	NewUpdatedAt string
	DDBTable     string
	DDBRecordID  string
	// Steps are the writes completed for this row, in order.
	Steps []Step
	Err   error
}

// stepFunc is called with a snapshot of the row after each completed
// step. It may be nil.
type stepFunc func(Result)

// done appends step to r.Steps and reports the new snapshot.
func (r *Result) done(step Step, record stepFunc) {
	r.Steps = append(r.Steps, step)
	r.emit(record)
}

// emit reports a snapshot of r. Before a write, it puts what rollback
// needs (MD5s, record id) in the report, in case the write lands but its
// step line is lost.
func (r *Result) emit(record stepFunc) {
	if record != nil {
		snap := *r
		snap.Steps = slices.Clone(r.Steps)
		record(snap)
	}
}

// localFile is an image selected for upload.
type localFile struct {
	path string
	size int64
	vars map[string]string // key template placeholder values
}

// target is a Target with its S3 client.
type target struct {
	Target
	client s3API
	tm     *transfermanager.Client
}

// object is an existing S3 object.
type object struct {
	key  string
	size int64
	etag string // without quotes
}

// backupKey is the key an existing object is backed up to:
// dir/name.png -> dir/name_backup.png.
func backupKey(key string) string {
	ext := path.Ext(key)
	return strings.TrimSuffix(key, ext) + "_backup" + ext
}

// dirPrefix is the "folder" part of key, with its trailing slash.
func dirPrefix(key string) string {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i+1]
	}
	return ""
}

// copySource is the URL-encoded "bucket/key" that CopyObject expects.
func copySource(bucket, key string) string {
	parts := strings.Split(bucket+"/"+key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// list returns the objects directly inside the folder prefix.
func (t *target) list(ctx context.Context, prefix string) ([]object, error) {
	var out []object
	p := s3.NewListObjectsV2Paginator(t.client, &s3.ListObjectsV2Input{
		Bucket:    aws.String(t.Bucket),
		Prefix:    aws.String(prefix),
		Delimiter: aws.String("/"),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, o := range page.Contents {
			out = append(out, object{
				key:  aws.ToString(o.Key),
				size: aws.ToInt64(o.Size),
				etag: strings.Trim(aws.ToString(o.ETag), `"`),
			})
		}
	}
	return out, nil
}

// matching returns the objects whose key equals key, ignoring case.
func matching(objs []object, key string) []object {
	var out []object
	for _, o := range objs {
		if strings.EqualFold(o.key, key) {
			out = append(out, o)
		}
	}
	return out
}

// isMD5ETag reports whether etag is the MD5 of the object's bytes, as it
// is for single-part uploads and copies not encrypted with SSE-KMS/SSE-C.
// Multipart ETags end in "-<parts>".
func isMD5ETag(etag string) bool {
	if len(etag) != 32 {
		return false
	}
	_, err := hex.DecodeString(etag)
	return err == nil
}

// md5Of returns the hex MD5 of o's bytes: its ETag when that is one,
// otherwise by downloading it.
func (t *target) md5Of(ctx context.Context, o object) (string, error) {
	if isMD5ETag(o.etag) {
		return o.etag, nil
	}
	out, err := t.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(t.Bucket), Key: aws.String(o.key)})
	if err != nil {
		return "", fmt.Errorf("download %s: %w", o.key, err)
	}
	defer out.Body.Close()
	h := md5.New()
	if _, err := io.Copy(h, out.Body); err != nil {
		return "", fmt.Errorf("download %s: %w", o.key, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileMD5(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// sameAsFile reports whether o holds exactly the bytes of f.
func (t *target) sameAsFile(ctx context.Context, o object, f localFile) (bool, error) {
	if o.size != f.size {
		return false, nil
	}
	remote, err := t.md5Of(ctx, o)
	if err != nil {
		return false, err
	}
	local, err := fileMD5(f.path)
	if err != nil {
		return false, err
	}
	return remote == local, nil
}

// sameObjects reports whether a and b hold the same bytes.
func (t *target) sameObjects(ctx context.Context, a, b object) (bool, error) {
	if a.size != b.size {
		return false, nil
	}
	ma, err := t.md5Of(ctx, a)
	if err != nil {
		return false, err
	}
	mb, err := t.md5Of(ctx, b)
	if err != nil {
		return false, err
	}
	return ma == mb, nil
}

// backup copies src to dst, refusing to overwrite an existing dst.
func (t *target) backup(ctx context.Context, src, dst string) error {
	_, err := t.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:      aws.String(t.Bucket),
		Key:         aws.String(dst),
		CopySource:  aws.String(copySource(t.Bucket, src)),
		IfNoneMatch: aws.String("*"),
	})
	if err != nil {
		return fmt.Errorf("back up %s to %s: %w", src, dst, err)
	}
	return nil
}

// backupLanded reports whether key exists and holds the bytes of src.
// Any error checking counts as no.
func (t *target) backupLanded(ctx context.Context, src object, key string) bool {
	objs, err := t.list(ctx, dirPrefix(key))
	if err != nil {
		return false
	}
	for _, o := range objs {
		if o.key == key {
			same, err := t.sameObjects(ctx, src, o)
			return err == nil && same
		}
	}
	return false
}

func (t *target) upload(ctx context.Context, f localFile, key string) error {
	r, err := os.Open(f.path)
	if err != nil {
		return err
	}
	defer r.Close()
	ct := mime.TypeByExtension(strings.ToLower(path.Ext(f.path)))
	if ct == "" {
		ct = "application/octet-stream"
	}
	_, err = t.tm.UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket:            aws.String(t.Bucket),
		Key:               aws.String(key),
		Body:              r,
		ContentType:       aws.String(ct),
		ChecksumAlgorithm: tmtypes.ChecksumAlgorithmSha256,
	})
	if err != nil {
		return fmt.Errorf("upload %s: %w", key, err)
	}
	return nil
}

// process uploads f to t, backing up whatever it would replace. In a dry
// run it makes only the read calls and reports the action it would take.
//
// A key is matched case-insensitively against the objects in its folder:
//   - none: upload.
//   - the exact key, same bytes: skip.
//   - the exact key, other bytes: copy it to its backup key, then upload
//     over it.
//   - a key differing only in case: copy it to its own backup key, upload
//     at the exact key, then delete it.
//
// An existing backup with the same bytes as the object to back up is a
// backup made by an earlier, interrupted run, and is reused; one with
// other bytes is never overwritten, and fails the file.
//
// record, if not nil, is called after each completed write. A failure
// before any write sets the action to fail; a failure during the writes
// keeps the intended action.
func (t *target) process(ctx context.Context, f localFile, dryRun bool, record stepFunc) Result {
	key := renderKey(t.KeyTemplate, f.vars)
	r := Result{LocalPath: f.path, Bucket: t.Bucket, Key: key}
	fail := func(err error) Result {
		r.Action, r.Err = ActionFail, err
		return r
	}
	// failKeepingAction is for failures after a write may have happened.
	failKeepingAction := func(err error) Result {
		r.Err = err
		return r
	}
	hashFile := func() error {
		m, err := fileMD5(f.path)
		r.UploadedMD5 = m
		return err
	}

	objs, err := t.list(ctx, dirPrefix(key))
	if err != nil {
		return fail(fmt.Errorf("list s3://%s/%s: %w", t.Bucket, dirPrefix(key), err))
	}
	var existing object
	switch m := matching(objs, key); len(m) {
	case 0:
		r.Action = ActionUpload
		if !dryRun {
			if err := hashFile(); err != nil {
				return fail(err)
			}
			r.emit(record)
			if err := t.upload(ctx, f, key); err != nil {
				return failKeepingAction(err)
			}
			r.done(StepUpload, record)
		}
		return r
	case 1:
		existing = m[0]
	default:
		return fail(fmt.Errorf("%d objects match the key ignoring case: %s", len(m), keysOf(m)))
	}

	if existing.key == key {
		same, err := t.sameAsFile(ctx, existing, f)
		if err != nil {
			return fail(err)
		}
		if same {
			r.Action = ActionSkipIdentical
			return r
		}
		r.Action = ActionBackupAndReplace
	} else {
		r.Action = ActionRenameVariant
	}

	r.ReplacedKey = existing.key
	r.BackupKey = backupKey(existing.key)
	needCopy := true
	switch b := matching(objs, r.BackupKey); len(b) {
	case 0:
	case 1:
		same, err := t.sameObjects(ctx, existing, b[0])
		if err != nil {
			return fail(err)
		}
		if !same {
			return fail(fmt.Errorf("backup %s already exists with different content", b[0].key))
		}
		r.BackupKey, needCopy = b[0].key, false
	default:
		return fail(fmt.Errorf("%d backups match ignoring case: %s", len(b), keysOf(b)))
	}

	r.BackupCreated = needCopy
	if dryRun {
		return r
	}
	if err := hashFile(); err != nil {
		return fail(err)
	}
	if r.ReplacedMD5, err = t.md5Of(ctx, existing); err != nil {
		return fail(err)
	}
	r.emit(record)
	if needCopy {
		if err := t.backup(ctx, existing.key, r.BackupKey); err != nil {
			// The copy may have landed even though the call failed (a
			// lost response). If it did, it is this run's backup, and
			// must be recorded so a rollback deletes it.
			if !t.backupLanded(ctx, existing, r.BackupKey) {
				return failKeepingAction(err)
			}
		}
		r.done(StepBackup, record)
	}
	if err := t.upload(ctx, f, key); err != nil {
		return failKeepingAction(err)
	}
	r.done(StepUpload, record)
	if existing.key != key {
		_, err := t.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(t.Bucket), Key: aws.String(existing.key)})
		if err != nil {
			return failKeepingAction(fmt.Errorf("delete %s after backing it up: %w", existing.key, err))
		}
		r.done(StepDeleteVariant, record)
	}
	return r
}

func keysOf(objs []object) string {
	ks := make([]string, len(objs))
	for i, o := range objs {
		ks[i] = o.key
	}
	return strings.Join(ks, ", ")
}
