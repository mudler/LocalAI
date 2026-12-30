// Package pages serves the pages of a user's workspace: small HTML pages, most
// often written by the assistant, that the UI shows in a sandboxed frame. A
// page is the folder pages/<name>/ of the user's home, with an index.html, an
// optional page.json (title, icon, description) and the page's data files.
//
// The service is the server side of the bridge that a page uses: it reads,
// writes and lists files inside the page's own folder and nowhere else, with
// the rights of the user who views the page. It never runs a page.
package pages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Layout and limits of a page.
const (
	// Dir is the folder of the user's home that holds one folder per page.
	Dir = "pages"
	// IndexFile is the page itself.
	IndexFile = "index.html"
	// MetaFile holds the title, icon and description of a page.
	MetaFile = "page.json"
	// MaxFileSize bounds index.html and every file the bridge reads or writes.
	MaxFileSize = 1 << 20
	// MaxPages bounds a listing.
	MaxPages = 200

	maxPathBytes = 256
	maxDepth     = 8
	maxMetaBytes = 16 << 10
	maxTitle     = 120
	maxDesc      = 500
)

// Who changed a page last, and where a page comes from.
const (
	AuthorYou       = "you"
	AuthorAssistant = "assistant"
	// SourceOwn is a page in the user's own home. Shared folders come later and
	// will be SourceShared, with the author's name.
	SourceOwn    = "own"
	SourceShared = "shared"
)

// Errors of the service. Test them with errors.Is.
var (
	ErrBadName     = errors.New("pages: a page name is lowercase letters, digits and dashes, at most 64")
	ErrBadPath     = errors.New("pages: the path is not a file of the page's folder")
	ErrNotFound    = errors.New("pages: not found")
	ErrTooLarge    = errors.New("pages: the file is larger than 1 MiB")
	ErrNotText     = errors.New("pages: the file is not UTF-8 text")
	ErrNotImage    = errors.New("pages: only a png, jpg, gif, webp, avif, bmp, ico or svg file can be read as an image")
	ErrReadOnly    = errors.New("pages: a page can write data files only (such as .json or .txt); ask the assistant to change the code of the page")
	ErrRateLimited = errors.New("pages: too many changes; wait a moment")
	// ErrFolderReadOnly means the viewer may only read the shared folder of the
	// page, so the page cannot write there either.
	ErrFolderReadOnly = errors.New("pages: you can only read this shared folder, so the page cannot save here")
	// ErrUserSharesOff means an administrator turned off the pages that
	// people share from their own homes.
	ErrUserSharesOff = errors.New("pages: pages that people share are turned off by an administrator")
	// ErrNoEmbed means a page that a person shared cannot run on Home or in
	// a slot, where it would start without a click.
	ErrNoEmbed = errors.New("pages: a page that a person shared cannot run on Home or in a slot; open it to run it")
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var iconRE = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// ValidName says whether name can name a page.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// CleanPath checks a path that a page names, relative to its own folder, and
// returns it unchanged. It refuses an absolute path, a parent or current folder
// segment, a backslash, a colon, a control character, an empty segment and a
// name the workspace would store under another form, so the path can only name
// something inside the folder. The workspace has no symbolic links, so a clean
// path cannot leave the folder through one either.
func CleanPath(rel string) (string, error) {
	if rel == "" || len(rel) > maxPathBytes || !utf8.ValidString(rel) || strings.HasPrefix(rel, "/") {
		return "", ErrBadPath
	}
	segs := strings.Split(rel, "/")
	if len(segs) > maxDepth {
		return "", ErrBadPath
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `\:`) {
			return "", ErrBadPath
		}
		for _, r := range s {
			if unicode.IsControl(r) {
				return "", ErrBadPath
			}
		}
		clean, err := workspace.CleanName(s)
		if err != nil || clean != s {
			return "", ErrBadPath
		}
	}
	return rel, nil
}

// Page is one page of a user.
type Page struct {
	Name        string
	Path        string // inside the home: /pages/<name>
	Title       string
	Icon        string
	Description string
	Source      string // SourceOwn or SourceShared
	// Author is who wrote the current index.html: AuthorYou or AuthorAssistant
	// for an own page. AuthorID is the principal that wrote it (a shared page's
	// author is another account).
	Author   string
	AuthorID string
	// Widget is the page's tile on Home, from the widget block of page.json;
	// nil when the page has none, and then it cannot be a tile.
	Widget *Widget
	// Grants are what the page asks to use (models, agents, the chat), from
	// the grants block of page.json. They grant nothing by themselves: see
	// grants.go.
	Grants []Grant
	// A shared page also has its shared folder (Folder, a workspace path, and
	// FolderID, the folder's node ID), whether the viewer may write in it, the
	// node ID of the page's own folder (PageID) and the hash of its code
	// (index.html, page.json and the files of CodeFiles), against which a
	// consent is kept. CodeFiles are the scripts, style sheets and modules of
	// the folder that the UI puts into the page: the UI loads no other text
	// file into a shared page.
	CodeFiles []string
	Folder    string
	FolderID  int64
	Writable  bool
	PageID    int64
	Hash      string
	MetaSize  int64 // of page.json, 0 when it has none
	// UserShared is set on a shared page that a person shared from their own
	// home through the page routes: no administrator vouched for it. Role is
	// then what the viewer may do (RoleView, RoleUse or RoleEdit), OwnerID is
	// the principal of the person whose home holds the page, and TurnedOff
	// says that an administrator turned such pages off, so the page is listed
	// and does not open.
	UserShared bool
	// OthersCanEdit is set on an own page that another account may write (an
	// edit grant): what they write is their code, not the owner's, so the
	// page runs for its owner only after a consent to its version, as a
	// shared page does, and never on Home or in a slot by itself.
	OthersCanEdit bool
	Role          string
	OwnerID       string
	TurnedOff     bool
	// UpdatedAt and UpdatedBy are the last change to anything in the folder.
	UpdatedAt time.Time
	UpdatedBy string
	Rev       int64
	Size      int64 // of index.html
}

// Widget sizes: the height of a page's tile on Home.
const (
	WidgetSmall  = "small"
	WidgetMedium = "medium"
	WidgetLarge  = "large"

	maxWidgetTitle = 60
)

// The width of a compact tile in a slot, in CSS pixels: a slot is about 40 px
// high, so the width is the only room a page can ask for.
const (
	CompactWidthMin     = 72
	CompactWidthDefault = 120
	CompactWidthMax     = 220
)

// Widget is the "widget" block of page.json: the page can be a tile on Home,
// where it runs in its compact mode at Size.
type Widget struct {
	Size  string // WidgetSmall, WidgetMedium or WidgetLarge
	Title string // optional short title of the tile
	// Compact is set when the page also has a layout for a slot (the chat
	// header, the sidebar footer, the composer toolbar): a strip about 40 px
	// high. Without it a slot shows the page as a button that opens it.
	Compact *Compact
}

// Compact is the "compact" entry of the widget block: true, or an object with
// the width the tile wants.
type Compact struct {
	Width int // CSS pixels, CompactWidthMin to CompactWidthMax
}

// ValidWidgetSize says whether s is a widget size.
func ValidWidgetSize(s string) bool {
	return s == WidgetSmall || s == WidgetMedium || s == WidgetLarge
}

// File is an entry of a page's folder, with its path relative to the folder.
type File struct {
	Path       string
	Kind       string // file or dir
	Size       int64
	Version    int64
	ConflictOf string // set when a write kept both versions
}

// Content is a text file of a page's folder.
type Content struct {
	File
	Content string
}

// Service serves the pages of each user's home.
type Service struct {
	f      *files.Service
	now    func() time.Time
	writes *limiter
	sends  *limiter
	refs   refCache
	// errs keeps the runtime errors of the pages (see errors.go).
	errs      ErrorStore
	errorRate *limiter
	// userShares says whether the pages that people share are on. Nil: on.
	userShares func() bool
}

// Option configures a Service.
type Option func(*Service)

// WithClock sets the clock of the rate limits, for tests.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// WithErrorStore sets where the errors of the pages are kept. Without it they
// are kept in memory.
func WithErrorStore(st ErrorStore) Option {
	return func(s *Service) {
		if st != nil {
			s.errs = st
		}
	}
}

// WithUserShares sets the switch of the pages that people share from their own
// homes. Without it they are on.
func WithUserShares(on func() bool) Option { return func(s *Service) { s.userShares = on } }

func (s *Service) userSharesOn() bool { return s.userShares == nil || s.userShares() }

// New returns the service on the files of the chats.
func New(f *files.Service, opts ...Option) *Service {
	s := &Service{f: f, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	// A page that saves on every keystroke must debounce; 30 writes a minute
	// with a burst of 20 is plenty for a person using a page.
	s.writes = newLimiter(20, 2*time.Second, s.now)
	// A throw in an animation frame repeats 60 times a second; the frame
	// counts repeats and the server keeps a burst, then one report in 2 s.
	s.errorRate = newLimiter(20, 2*time.Second, s.now)
	if s.errs == nil {
		s.errs, _ = NewJSONErrors("")
	}
	// A message to the assistant starts a turn, which costs far more.
	s.sends = newLimiter(3, 20*time.Second, s.now)
	return s
}

func (s *Service) actor(principal string) workspace.Actor { return s.f.Actor(principal) }

// loc is where a page lives and who looks at it: the page's folder in the
// workspace and the viewer's actor. Every call of the bridge goes through one,
// so an own page and a shared page are read and written the same way, with the
// viewer's own rights.
type loc struct {
	a      workspace.Actor
	folder string // workspace path of pages/<name>
	name   string
	key    string // the rate limit bucket
	// shared pages run only with a consent to their code, so their hash
	// covers the files of code too.
	shared bool
	// guarded marks an own page that others may write: it needs a consent
	// like a shared page.
	guarded bool
}

// own returns the location of a page of the user's home. A page that another
// person may write (files.Service.OthersWrite) is the user's page, but it
// would run as the user's own with code they did not write: it is guarded,
// so it runs only after a consent to its version (Trust.OwnAllow), as a shared
// page does.
func (s *Service) own(ctx context.Context, principal, name string) (loc, error) {
	if !ValidName(name) {
		return loc{}, ErrBadName
	}
	folder, err := s.f.Abs(principal, "/"+Dir+"/"+name)
	if err != nil {
		return loc{}, err
	}
	others, err := s.f.OthersWrite(ctx, principal)
	if err != nil {
		return loc{}, err
	}
	guarded := others.Covers(folder)
	return loc{a: s.actor(principal), folder: folder, name: name, key: principal + "/" + name, shared: guarded, guarded: guarded}, nil
}

// path returns the workspace path of rel, a path that CleanPath accepted,
// inside the page's folder; rel "" is the folder.
func (l loc) path(rel string) string {
	if rel == "" {
		return l.folder
	}
	return l.folder + "/" + rel
}

func mapNotFound(err error) error {
	if errors.Is(err, workspace.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// List returns the pages of the user's home, sorted by name. A folder of pages/
// without an index.html, or with a name that is not a page name, is left out.
func (s *Service) List(ctx context.Context, principal string) ([]Page, error) {
	dir, err := s.f.Abs(principal, "/"+Dir)
	if err != nil {
		return nil, err
	}
	return s.listIn(ctx, s.actor(principal), dir, func(name string) (loc, error) { return s.own(ctx, principal, name) }, func(p *Page) {
		p.Path = "/" + Dir + "/" + p.Name
	})
}

// listIn lists the pages of one pages/ folder.
func (s *Service) listIn(ctx context.Context, a workspace.Actor, dir string, at func(string) (loc, error), fill func(*Page)) ([]Page, error) {
	kids, err := s.f.Store().List(ctx, a, dir)
	if errors.Is(err, workspace.ErrNotFound) {
		return []Page{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Page{}
	for _, k := range kids {
		if k.Kind != workspace.KindDir || !ValidName(k.Name) {
			continue
		}
		l, err := at(k.Name)
		if err != nil {
			continue
		}
		p, err := s.getAt(ctx, l)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		fill(&p)
		out = append(out, p)
		if len(out) == MaxPages {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// existsAt checks that the page has an index.html: the bridge works only for
// a page, so a write can never create one.
func (s *Service) existsAt(ctx context.Context, l loc) error {
	n, err := s.f.Store().Stat(ctx, l.a, l.path(IndexFile))
	if err != nil {
		return mapNotFound(err)
	}
	if n.Kind != workspace.KindFile {
		return ErrNotFound
	}
	return nil
}

// Get returns one page.
func (s *Service) Get(ctx context.Context, principal, name string) (Page, error) {
	l, err := s.own(ctx, principal, name)
	if err != nil {
		return Page{}, err
	}
	p, err := s.getAt(ctx, l)
	if err != nil {
		return Page{}, err
	}
	p.Path = "/" + Dir + "/" + name
	return p, nil
}

func (s *Service) getAt(ctx context.Context, l loc) (Page, error) {
	index, err := s.f.Store().Stat(ctx, l.a, l.path(IndexFile))
	if err != nil {
		return Page{}, mapNotFound(err)
	}
	if index.Kind != workspace.KindFile {
		return Page{}, ErrNotFound
	}
	p := Page{Name: l.name, Title: l.name, Source: SourceOwn, Author: AuthorYou, UpdatedBy: AuthorYou, Rev: index.Rev, Size: index.Size, OthersCanEdit: l.guarded}
	meta := s.readMeta(ctx, l.a, l.folder, &p)
	p.MetaSize = meta.Size
	var code []codeFile
	if l.shared {
		var over bool
		code, over = s.codeSet(ctx, l, index)
		for _, f := range code {
			p.CodeFiles = append(p.CodeFiles, f.path)
		}
		if over {
			code = append(code, codeFile{path: "\x00more", missing: true})
		}
	}
	p.Hash = codeHash(index, meta, code)
	if dir, err := s.f.Store().Stat(ctx, l.a, l.folder); err == nil {
		p.PageID = dir.ID
	}
	if cs, ok := s.last(ctx, l.a, l.folder); ok {
		p.UpdatedAt, p.UpdatedBy, p.Rev = cs.CreatedAt, authorOf(cs), cs.Rev
	}
	if cs, ok := s.last(ctx, l.a, l.path(IndexFile)); ok {
		p.Author, p.AuthorID = authorOf(cs), cs.Actor
	}
	return p, nil
}

func (s *Service) last(ctx context.Context, a workspace.Actor, p string) (workspace.ChangeSet, bool) {
	h, err := s.f.Store().History(ctx, a, workspace.HistoryQuery{Path: p, Limit: 1})
	if err != nil || len(h) == 0 {
		return workspace.ChangeSet{}, false
	}
	return h[0], true
}

// authorOf tells who made a change set: a chat's tools are the assistant;
// everything else (the user, an upload, an undo, a page) is the user.
func authorOf(cs workspace.ChangeSet) string {
	if cs.Kind == workspace.ChangeAgent || cs.ChatID != "" {
		return AuthorAssistant
	}
	return AuthorYou
}

// readMeta fills the title, icon and description from page.json and returns
// its node (zero when there is none). A missing or broken file keeps the
// defaults: the metadata is a nicety, never a reason for a page not to show.
func (s *Service) readMeta(ctx context.Context, a workspace.Actor, folder string, p *Page) workspace.Node {
	r, n, err := s.f.Store().Open(ctx, a, folder+"/"+MetaFile)
	if err != nil {
		return workspace.Node{}
	}
	defer func() { _ = r.Close() }()
	if n.Kind != workspace.KindFile {
		return workspace.Node{}
	}
	if n.Size > maxMetaBytes {
		return n
	}
	var m struct {
		Title       string          `json:"title"`
		Icon        string          `json:"icon"`
		Description string          `json:"description"`
		Widget      json.RawMessage `json:"widget"`
		Grants      json.RawMessage `json:"grants"`
	}
	if err := json.NewDecoder(io.LimitReader(r, maxMetaBytes)).Decode(&m); err != nil {
		return n
	}
	if t := clip(m.Title, maxTitle); t != "" {
		p.Title = t
	}
	if iconRE.MatchString(m.Icon) {
		p.Icon = m.Icon
	}
	p.Description = clip(m.Description, maxDesc)
	p.Widget = parseWidget(m.Widget)
	p.Grants = grantsOf(m.Grants)
	return n
}

// parseWidget reads the widget block of page.json. An object makes the page
// a tile; a size it does not know is medium, so a typo shows a tile and not a
// message. Anything that is not an object (false, null, a string) is no tile.
func parseWidget(raw json.RawMessage) *Widget {
	if len(raw) == 0 {
		return nil
	}
	var w struct {
		Size    any             `json:"size"`
		Title   any             `json:"title"`
		Compact json.RawMessage `json:"compact"`
	}
	if raw[0] != '{' || json.Unmarshal(raw, &w) != nil {
		return nil
	}
	out := &Widget{Size: WidgetMedium}
	if size, ok := w.Size.(string); ok && ValidWidgetSize(strings.ToLower(strings.TrimSpace(size))) {
		out.Size = strings.ToLower(strings.TrimSpace(size))
	}
	if title, ok := w.Title.(string); ok {
		out.Title = clip(title, maxWidgetTitle)
	}
	out.Compact = parseCompact(w.Compact)
	return out
}

// parseCompact reads the compact entry of the widget block: true or an object
// makes the page a compact tile, anything else does not. A width out of its
// bounds is clamped, so a typo still shows a tile.
func parseCompact(raw json.RawMessage) *Compact {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0:
		return nil
	case bytes.Equal(raw, []byte("true")):
		return &Compact{Width: CompactWidthDefault}
	case raw[0] != '{':
		return nil
	}
	var c struct {
		Width any `json:"width"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return nil
	}
	out := &Compact{Width: CompactWidthDefault}
	if w, ok := c.Width.(float64); ok {
		out.Width = min(max(int(w), CompactWidthMin), CompactWidthMax)
	}
	return out
}

// clip trims white space, drops control characters and cuts s to max bytes on
// a rune boundary.
func clip(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	for len(s) > max {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// Source returns a page with the text of its index.html.
func (s *Service) Source(ctx context.Context, principal, name string) (Page, string, error) {
	p, err := s.Get(ctx, principal, name)
	if err != nil {
		return Page{}, "", err
	}
	c, err := s.Read(ctx, principal, name, IndexFile)
	if err != nil {
		return Page{}, "", err
	}
	return p, c.Content, nil
}

// Read returns a text file of the page's folder.
func (s *Service) Read(ctx context.Context, principal, name, rel string) (Content, error) {
	l, err := s.own(ctx, principal, name)
	if err != nil {
		return Content{}, err
	}
	return s.readAt(ctx, l, rel)
}

func (s *Service) readAt(ctx context.Context, l loc, rel string) (Content, error) {
	f, body, err := s.bytesAt(ctx, l, rel)
	if err != nil {
		return Content{}, err
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return Content{}, ErrNotText
	}
	return Content{File: f, Content: string(body)}, nil
}

// bytesAt reads a file of the page's folder, at most MaxFileSize.
func (s *Service) bytesAt(ctx context.Context, l loc, rel string) (File, []byte, error) {
	rel, err := CleanPath(rel)
	if err != nil {
		return File{}, nil, err
	}
	if err := s.existsAt(ctx, l); err != nil {
		return File{}, nil, err
	}
	r, n, err := s.f.Store().Open(ctx, l.a, l.path(rel))
	if err != nil {
		return File{}, nil, mapNotFound(err)
	}
	defer func() { _ = r.Close() }()
	if n.Kind != workspace.KindFile {
		return File{}, nil, ErrNotFound
	}
	if n.Size > MaxFileSize {
		return File{}, nil, ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(r, MaxFileSize+1))
	if err != nil {
		return File{}, nil, fmt.Errorf("pages: read %s: %w", rel, err)
	}
	if len(body) > MaxFileSize {
		return File{}, nil, ErrTooLarge
	}
	return File{Path: rel, Kind: string(n.Kind), Size: n.Size, Version: n.Version}, body, nil
}

// The images that the UI may put into a page as data: URLs, by extension. The
// bridge of a page reads only text; the UI reads these for an <img>, a
// <source> or a CSS url() of the page before the page runs.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".bmp": "image/bmp", ".ico": "image/x-icon",
	".svg": "image/svg+xml",
}

// ImageType is the media type of an image path, by its extension.
func ImageType(rel string) (string, bool) {
	t, ok := imageTypes[strings.ToLower(path.Ext(rel))]
	return t, ok
}

// Image is an image file of a page's folder.
type Image struct {
	File
	MediaType string // from the extension, never from the content
	Data      []byte
}

// ReadImage returns an image file of the page's folder as bytes. Only the
// extensions of ImageType are read; anything else is ErrNotImage, so this is
// no way to read an arbitrary binary file.
func (s *Service) ReadImage(ctx context.Context, principal, name, rel string) (Image, error) {
	l, err := s.own(ctx, principal, name)
	if err != nil {
		return Image{}, err
	}
	return s.readImageAt(ctx, l, rel)
}

func (s *Service) readImageAt(ctx context.Context, l loc, rel string) (Image, error) {
	if _, err := CleanPath(rel); err != nil {
		return Image{}, err
	}
	t, ok := ImageType(rel)
	if !ok {
		return Image{}, ErrNotImage
	}
	f, body, err := s.bytesAt(ctx, l, rel)
	if err != nil {
		return Image{}, err
	}
	return Image{File: f, MediaType: t, Data: body}, nil
}

// Write stores a file in the page's folder and creates missing folders. With
// base, the version the page read, a file that changed since is kept and the
// new content goes to a conflict copy; without, the file is replaced. A page
// writes data files only (see IsCodeFile), so it cannot rewrite its own code.
func (s *Service) Write(ctx context.Context, principal, name, rel string, body []byte, base int64) (File, error) {
	if !ValidName(name) {
		return File{}, ErrBadName
	}
	if _, err := CleanPath(rel); err != nil {
		return File{}, err
	}
	l, err := s.own(ctx, principal, name)
	if err != nil {
		return File{}, ErrBadPath
	}
	return s.writeAt(ctx, l, rel, body, base)
}

func (s *Service) writeAt(ctx context.Context, l loc, rel string, body []byte, base int64) (File, error) {
	rel, err := CleanPath(rel)
	if err != nil {
		return File{}, err
	}
	if first := workspace.FoldName(strings.SplitN(rel, "/", 2)[0]); first == workspace.FoldName(IndexFile) || first == workspace.FoldName(MetaFile) || IsCodeFile(rel) {
		return File{}, ErrReadOnly
	}
	if l.shared {
		// A file that the page's code names is code too.
		p, err := s.getAt(ctx, l)
		if err != nil {
			return File{}, err
		}
		if isCode(p, rel) {
			return File{}, ErrReadOnly
		}
	}
	if len(body) > MaxFileSize {
		return File{}, ErrTooLarge
	}
	if err := s.existsAt(ctx, l); err != nil {
		return File{}, err
	}
	if !s.writes.allow(l.key) {
		return File{}, ErrRateLimited
	}
	opts := workspace.PutOptions{MaxSize: MaxFileSize, Title: "Page " + l.name + ": save " + rel}
	if base > 0 {
		opts.BaseVersion = base
	} else {
		opts.Overwrite = true
	}
	n, err := s.f.Store().Put(ctx, l.a, l.path(rel), bytes.NewReader(body), opts)
	if err != nil && !errors.Is(err, workspace.ErrCommitted) {
		switch {
		case errors.Is(err, workspace.ErrTooLarge):
			return File{}, ErrTooLarge
		case errors.Is(err, workspace.ErrReadOnly):
			return File{}, ErrFolderReadOnly
		}
		return File{}, mapNotFound(err)
	}
	return l.file(n), nil
}

// file is a node as the page sees it: its path relative to the page's folder.
func (l loc) file(n workspace.Node) File {
	prefix := l.folder + "/"
	f := File{Path: strings.TrimPrefix(n.Path, prefix), Kind: string(n.Kind), Size: n.Size, Version: n.Version}
	if n.ConflictOf != "" {
		f.ConflictOf = strings.TrimPrefix(n.ConflictOf, prefix)
	}
	return f
}

// ListFiles lists a folder of the page; dir "" is the page's folder.
func (s *Service) ListFiles(ctx context.Context, principal, name, dir string) ([]File, error) {
	l, err := s.own(ctx, principal, name)
	if err != nil {
		return nil, err
	}
	return s.listAt(ctx, l, dir)
}

func (s *Service) listAt(ctx context.Context, l loc, dir string) ([]File, error) {
	if dir != "" {
		var err error
		if dir, err = CleanPath(dir); err != nil {
			return nil, err
		}
	}
	if err := s.existsAt(ctx, l); err != nil {
		return nil, err
	}
	kids, err := s.f.Store().List(ctx, l.a, l.path(dir))
	if err != nil {
		return nil, mapNotFound(err)
	}
	out := make([]File, 0, len(kids))
	for _, k := range kids {
		out = append(out, l.file(k))
	}
	return out, nil
}

// Guarded says whether the own page name needs a consent to run: another
// account may write it.
func (s *Service) Guarded(ctx context.Context, principal, name string) (bool, error) {
	l, err := s.own(ctx, principal, name)
	return l.guarded, err
}

// AllowSend says whether a page may send another message to a chat now.
func (s *Service) AllowSend(principal, name string) bool {
	return s.sends.allow(principal + "/" + name)
}
