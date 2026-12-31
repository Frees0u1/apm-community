// Package mcpserver serves the MCP endpoint of the admin listener. An agent
// uses it to manage drafts and revisions without a token.
//
// The handler does not check the Host header, the cross-origin header or the
// token. The admin listener wraps it with the Host and cross-origin checks.
// The SDK adds its own DNS-rebinding protection.
package mcpserver

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"design-draft-host/internal/store"
)

const (
	// DefaultReadBytes is the default and the largest size of one read_file
	// result.
	DefaultReadBytes = 256 << 10

	maxInlineFiles = 200
)

// errInput marks an error in the caller input.
var errInput = errors.New("invalid input")

func inputErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errInput, fmt.Sprintf(format, a...))
}

type server struct {
	st       *store.Store
	policy   *store.PathPolicy
	viewBase string
	log      *slog.Logger
}

// New returns the handler of the MCP endpoint. policy decides which local
// paths push_revision may read; a nil policy refuses every path. viewBase is
// the base URL of the view listener, for example "http://127.0.0.1:8792".
func New(st *store.Store, policy *store.PathPolicy, viewBase string, logger *slog.Logger) http.Handler {
	s := &server{st: st, policy: policy, viewBase: strings.TrimRight(viewBase, "/"), log: logger}
	srv := mcp.NewServer(&mcp.Implementation{Name: "design-draft-host", Version: "1.0.0"}, nil)
	s.addTools(srv)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, streamOptions)
}

const (
	// SessionTimeout closes a session that gets no request for this long. A
	// client that crashes, or does not send DELETE, then leaves no session in
	// memory for ever.
	SessionTimeout = 30 * time.Minute

	// MaxRequestBytes is the largest body of one /mcp request. It fits the
	// largest revision (store.MaxRevisionBytes) as base64 (4/3) and the JSON
	// around it. The SDK default of 4 MiB would refuse a large inline
	// push_revision with a transport error.
	MaxRequestBytes = store.MaxRevisionBytes/3*4 + 1<<20
)

var streamOptions = &mcp.StreamableHTTPOptions{
	// Keep the DNS-rebinding protection of the SDK on.
	DisableLocalhostProtection: false,
	SessionTimeout:             SessionTimeout,
	MaxRequestBodyBytes:        MaxRequestBytes,
}

func boolPtr(b bool) *bool { return &b }

var (
	readOnly    = &mcp.ToolAnnotations{ReadOnlyHint: true}
	additive    = &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)}
	destructive = &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)}
)

func (s *server) addTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "list_drafts", Description: "List drafts. Filter by PR, issue or status.", Annotations: readOnly}, s.listDrafts)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_draft", Description: "Get one draft and its revisions.", Annotations: readOnly}, s.getDraft)
	mcp.AddTool(srv, &mcp.Tool{Name: "create_draft", Description: "Create a draft. The default slug is pr-<n> when pr is set.", Annotations: additive}, s.createDraft)
	mcp.AddTool(srv, &mcp.Tool{Name: "update_draft", Description: "Change the title, the PR, the issue or the status of a draft.", Annotations: additive}, s.updateDraft)
	mcp.AddTool(srv, &mcp.Tool{Name: "push_revision", Description: "Add a revision from an absolute path (a folder or an archive under the allowed roots) or from inline files. Give exactly one of path and files. A request body is limited to about 66 MiB, so send a large revision with path.", Annotations: additive}, s.pushRevision)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_revision", Description: "Get the metadata and the file list of one revision.", Annotations: readOnly}, s.getRevision)
	mcp.AddTool(srv, &mcp.Tool{Name: "read_file", Description: "Read one text file of a revision, up to a size limit.", Annotations: readOnly}, s.readFile)
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_revision", Description: "Delete one revision. Needs confirm: true.", Annotations: destructive}, s.deleteRevision)
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_draft", Description: "Delete a draft and all its revisions. Needs confirm: true.", Annotations: destructive}, s.deleteDraft)
}

// fail turns an error into the error of a tool result. Input errors and store
// client errors keep their text. Any other error is logged and answered with a
// fixed text.
func (s *server) fail(tool string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errInput) || isClientError(err) {
		return err
	}
	s.log.Error("tool failed", "tool", tool, "error", err.Error())
	return errors.New("internal error")
}

var clientErrors = []error{
	store.ErrInvalidSlug, store.ErrInvalidStatus, store.ErrUnsafePath, store.ErrLink,
	store.ErrSpecialFile, store.ErrDuplicate, store.ErrFileType, store.ErrTooManyFiles,
	store.ErrSizeMismatch, store.ErrPrivateKey, store.ErrEmptyRevision,
	store.ErrInvalidArchive, store.ErrPathNotAllowed, store.ErrNotFound, store.ErrExists,
	store.ErrRevisionTooBig, store.ErrFileTooLarge,
}

func isClientError(err error) bool {
	for _, c := range clientErrors {
		if errors.Is(err, c) {
			return true
		}
	}
	return false
}

// draftOut makes an empty revision list encode as [] and not as null.
func draftOut(d store.Draft) store.Draft {
	if d.Revisions == nil {
		d.Revisions = []store.Revision{}
	}
	return d
}

// ---- list_drafts

type listIn struct {
	PR     int    `json:"pr,omitempty" jsonschema:"only drafts of this PR number"`
	Issue  int    `json:"issue,omitempty" jsonschema:"only drafts of this issue number"`
	Status string `json:"status,omitempty" jsonschema:"only drafts with this status: active or archived"`
}

type listOut struct {
	Drafts []store.Draft `json:"drafts"`
}

func (s *server) listDrafts(_ context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
	if in.Status != "" && in.Status != store.StatusActive && in.Status != store.StatusArchived {
		return nil, listOut{}, inputErr("status must be %q or %q", store.StatusActive, store.StatusArchived)
	}
	out := listOut{Drafts: []store.Draft{}}
	for _, d := range s.st.ListDrafts() {
		if (in.PR != 0 && d.PR != in.PR) || (in.Issue != 0 && d.Issue != in.Issue) ||
			(in.Status != "" && d.Status != in.Status) {
			continue
		}
		out.Drafts = append(out.Drafts, draftOut(d))
	}
	return nil, out, nil
}

// ---- get_draft

type slugIn struct {
	Slug string `json:"slug" jsonschema:"the draft slug"`
}

func (s *server) getDraft(_ context.Context, _ *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, store.Draft, error) {
	d, err := s.st.GetDraft(in.Slug)
	if err != nil {
		return nil, store.Draft{}, s.fail("get_draft", err)
	}
	return nil, draftOut(d), nil
}

// ---- create_draft

type createIn struct {
	Slug  string `json:"slug,omitempty" jsonschema:"the draft slug; the default is pr-<n> when pr is set"`
	Title string `json:"title,omitempty" jsonschema:"the draft title"`
	PR    int    `json:"pr,omitempty" jsonschema:"the PR number"`
	Issue int    `json:"issue,omitempty" jsonschema:"the issue number"`
}

func (s *server) createDraft(_ context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, store.Draft, error) {
	slug := in.Slug
	if slug == "" {
		if in.PR <= 0 {
			return nil, store.Draft{}, inputErr("give a slug, or a pr number for the default slug pr-<n>")
		}
		slug = fmt.Sprintf("pr-%d", in.PR)
	}
	d, err := s.st.CreateDraft(slug, in.Title, in.PR, in.Issue)
	if err != nil {
		return nil, store.Draft{}, s.fail("create_draft", err)
	}
	return nil, draftOut(d), nil
}

// ---- update_draft

type updateIn struct {
	Slug   string  `json:"slug" jsonschema:"the draft slug"`
	Title  *string `json:"title,omitempty" jsonschema:"new title"`
	PR     *int    `json:"pr,omitempty" jsonschema:"new PR number"`
	Issue  *int    `json:"issue,omitempty" jsonschema:"new issue number"`
	Status *string `json:"status,omitempty" jsonschema:"new status: active or archived"`
}

func (s *server) updateDraft(_ context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, store.Draft, error) {
	d, err := s.st.UpdateDraft(in.Slug, store.DraftUpdate{Title: in.Title, PR: in.PR, Issue: in.Issue, Status: in.Status})
	if err != nil {
		return nil, store.Draft{}, s.fail("update_draft", err)
	}
	return nil, draftOut(d), nil
}

// ---- push_revision

type inlineFile struct {
	Name   string `json:"name" jsonschema:"the relative path of the file in the revision"`
	Text   string `json:"text,omitempty" jsonschema:"the content as UTF-8 text"`
	Base64 string `json:"base64,omitempty" jsonschema:"the content as base64; use it for binary files"`
}

type pushIn struct {
	Slug   string       `json:"slug" jsonschema:"the draft slug"`
	Path   string       `json:"path,omitempty" jsonschema:"absolute path of a folder or an archive (.zip, .tar.gz, .tgz) or one file, under the allowed roots"`
	Files  []inlineFile `json:"files,omitempty" jsonschema:"inline files; use instead of path"`
	Note   string       `json:"note,omitempty" jsonschema:"a note for the revision"`
	Commit string       `json:"commit,omitempty" jsonschema:"the commit the revision was built from"`
}

type pushOut struct {
	Reference string         `json:"reference" jsonschema:"the reference <slug>/r<N>"`
	URL       string         `json:"url" jsonschema:"the local view URL"`
	Revision  store.Revision `json:"revision"`
}

func (s *server) pushRevision(_ context.Context, _ *mcp.CallToolRequest, in pushIn) (*mcp.CallToolResult, pushOut, error) {
	var src store.Source
	switch {
	case in.Path != "" && len(in.Files) > 0:
		return nil, pushOut{}, inputErr("give path or files, not both")
	case in.Path != "":
		var err error
		if src, err = s.pathSource(in.Path); err != nil {
			return nil, pushOut{}, s.fail("push_revision", err)
		}
	case len(in.Files) > 0:
		var err error
		if src, err = inlineSource(in.Files); err != nil {
			return nil, pushOut{}, s.fail("push_revision", err)
		}
	default:
		return nil, pushOut{}, inputErr("give path or files")
	}
	rev, err := s.st.AddRevision(in.Slug, src, store.RevisionMeta{Note: in.Note, Commit: in.Commit})
	if err != nil {
		return nil, pushOut{}, s.fail("push_revision", err)
	}
	return nil, pushOut{
		Reference: fmt.Sprintf("%s/r%d", in.Slug, rev.N),
		URL:       fmt.Sprintf("%s/p/%s/r%d/", s.viewBase, in.Slug, rev.N),
		Revision:  rev,
	}, nil
}

// pathSource checks path against the policy, then reads the real path that the
// policy returned.
func (s *server) pathSource(path string) (store.Source, error) {
	if !filepath.IsAbs(path) {
		return store.Source{}, inputErr("path must be absolute")
	}
	if s.policy == nil {
		return store.Source{}, fmt.Errorf("%w: no allowed roots are set", store.ErrPathNotAllowed)
	}
	real, err := s.policy.Check(path)
	if err != nil {
		return store.Source{}, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return store.Source{}, fmt.Errorf("%w: %v", store.ErrPathNotAllowed, err)
	}
	if info.IsDir() {
		return store.FromDir(real), nil
	}
	return store.FromPath(real), nil
}

func inlineSource(files []inlineFile) (store.Source, error) {
	if len(files) > maxInlineFiles {
		return store.Source{}, fmt.Errorf("%w: %d inline files", store.ErrTooManyFiles, len(files))
	}
	out := make([]store.File, 0, len(files))
	for _, f := range files {
		if f.Name == "" {
			return store.Source{}, inputErr("an inline file has no name")
		}
		if (f.Text != "") == (f.Base64 != "") {
			return store.Source{}, inputErr("file %q: give text or base64, not both and not none", f.Name)
		}
		data := []byte(f.Text)
		if f.Base64 != "" {
			var err error
			if data, err = base64.StdEncoding.DecodeString(f.Base64); err != nil {
				return store.Source{}, inputErr("file %q: base64 is not valid", f.Name)
			}
		}
		out = append(out, store.File{Name: f.Name, Data: data})
	}
	return store.FromFiles(out), nil
}

// ---- get_revision

type revIn struct {
	Slug     string `json:"slug" jsonschema:"the draft slug"`
	Revision int    `json:"revision" jsonschema:"the revision number N of rN"`
}

type fileInfo struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

type revOut struct {
	Reference string         `json:"reference"`
	URL       string         `json:"url"`
	Revision  store.Revision `json:"revision"`
	Files     []fileInfo     `json:"files"`
}

func (s *server) findRevision(slug string, n int) (store.Revision, error) {
	d, err := s.st.GetDraft(slug)
	if err != nil {
		return store.Revision{}, err
	}
	for _, r := range d.Revisions {
		if r.N == n {
			return r, nil
		}
	}
	return store.Revision{}, fmt.Errorf("%w: revision %d of %q", store.ErrNotFound, n, slug)
}

func (s *server) getRevision(_ context.Context, _ *mcp.CallToolRequest, in revIn) (*mcp.CallToolResult, revOut, error) {
	rev, err := s.findRevision(in.Slug, in.Revision)
	if err != nil {
		return nil, revOut{}, s.fail("get_revision", err)
	}
	dir, err := s.st.RevisionDir(in.Slug, in.Revision)
	if err != nil {
		return nil, revOut{}, s.fail("get_revision", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, revOut{}, s.fail("get_revision", err)
	}
	defer root.Close()
	files := []fileInfo{}
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, fileInfo{Path: p, Bytes: info.Size()})
		return nil
	})
	if err != nil {
		return nil, revOut{}, s.fail("get_revision", err)
	}
	return nil, revOut{
		Reference: fmt.Sprintf("%s/r%d", in.Slug, rev.N),
		URL:       fmt.Sprintf("%s/p/%s/r%d/", s.viewBase, in.Slug, rev.N),
		Revision:  rev,
		Files:     files,
	}, nil
}

// ---- read_file

type readIn struct {
	Slug     string `json:"slug" jsonschema:"the draft slug"`
	Revision int    `json:"revision" jsonschema:"the revision number N of rN"`
	Path     string `json:"path" jsonschema:"the relative path of the file in the revision"`
	MaxBytes int    `json:"max_bytes,omitempty" jsonschema:"a lower size limit in bytes; the default and the largest is 262144"`
}

type readOut struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
	Text  string `json:"text"`
}

func (s *server) readFile(_ context.Context, _ *mcp.CallToolRequest, in readIn) (*mcp.CallToolResult, readOut, error) {
	limit := DefaultReadBytes
	if in.MaxBytes < 0 {
		return nil, readOut{}, inputErr("max_bytes must not be negative")
	}
	if in.MaxBytes > 0 && in.MaxBytes < limit {
		limit = in.MaxBytes
	}
	if in.Path == "" {
		return nil, readOut{}, inputErr("give the path of a file")
	}
	if !store.IsTextFile(in.Path) {
		return nil, readOut{}, inputErr("only text files can be read (html, htm, css, js, mjs, json, txt, md, svg)")
	}
	dir, err := s.st.RevisionDir(in.Slug, in.Revision)
	if err != nil {
		return nil, readOut{}, s.fail("read_file", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, readOut{}, s.fail("read_file", err)
	}
	defer root.Close()
	f, err := root.Open(in.Path)
	if err != nil {
		// A missing file and a refused path give the same answer.
		return nil, readOut{}, fmt.Errorf("%w: file %q", store.ErrNotFound, in.Path)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, readOut{}, fmt.Errorf("%w: file %q", store.ErrNotFound, in.Path)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, readOut{}, s.fail("read_file", err)
	}
	if len(data) > limit {
		return nil, readOut{}, inputErr("file %q is over the limit of %d bytes", in.Path, limit)
	}
	return nil, readOut{Path: in.Path, Bytes: len(data), Text: string(data)}, nil
}

// ---- delete_revision, delete_draft

type deleteRevIn struct {
	Slug     string `json:"slug" jsonschema:"the draft slug"`
	Revision int    `json:"revision" jsonschema:"the revision number N of rN"`
	Confirm  bool   `json:"confirm,omitempty" jsonschema:"must be true to delete"`
}

type deleteDraftIn struct {
	Slug    string `json:"slug" jsonschema:"the draft slug"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true to delete"`
}

type deleteOut struct {
	Deleted string `json:"deleted"`
}

func (s *server) deleteRevision(_ context.Context, _ *mcp.CallToolRequest, in deleteRevIn) (*mcp.CallToolResult, deleteOut, error) {
	if !in.Confirm {
		return nil, deleteOut{}, inputErr("delete_revision changes nothing without confirm: true")
	}
	if err := s.st.DeleteRevision(in.Slug, in.Revision); err != nil {
		return nil, deleteOut{}, s.fail("delete_revision", err)
	}
	return nil, deleteOut{Deleted: fmt.Sprintf("%s/r%d", in.Slug, in.Revision)}, nil
}

func (s *server) deleteDraft(_ context.Context, _ *mcp.CallToolRequest, in deleteDraftIn) (*mcp.CallToolResult, deleteOut, error) {
	if !in.Confirm {
		return nil, deleteOut{}, inputErr("delete_draft changes nothing without confirm: true")
	}
	if err := s.st.DeleteDraft(in.Slug); err != nil {
		return nil, deleteOut{}, s.fail("delete_draft", err)
	}
	return nil, deleteOut{Deleted: in.Slug}, nil
}
