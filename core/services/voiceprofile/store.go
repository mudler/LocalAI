// Package voiceprofile stores reusable voice-cloning reference clips and
// their transcripts. Profiles are immutable after creation so an in-flight
// synthesis request always sees the same audio and text it selected.
package voiceprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-audio/wav"
	"github.com/google/uuid"
	"github.com/mudler/xlog"
)

const (
	// DirectoryName is the persistent subdirectory created below DataPath.
	DirectoryName = "voice-profiles"

	// MaxAudioBytes caps a stored reference clip at 50 MiB. The HTTP and MCP
	// surfaces share this service-level limit so neither can bypass it.
	MaxAudioBytes int64 = 50 * 1024 * 1024
	MaxReferences       = 10

	MinAudioDuration = time.Second
	MaxAudioDuration = 2 * time.Minute

	maxNameRunes        = 80
	maxDescriptionRunes = 500
	maxTranscriptRunes  = 4000
	maxLanguageRunes    = 35

	metadataFileName = "profile.json"
	audioFileName    = "reference.wav"
	referencePrefix  = "localai://voice-profiles/"
)

var (
	ErrNotFound        = errors.New("voice profile not found")
	ErrInvalidInput    = errors.New("invalid voice profile")
	ErrConsentRequired = errors.New("voice cloning consent must be confirmed")
	ErrAudioTooLarge   = errors.New("voice reference exceeds the maximum size")
	ErrUnsupportedWAV  = errors.New("voice reference must be a PCM WAV file")
	ErrQuotaExceeded   = errors.New("voice profile limit reached")
	ErrForbidden       = errors.New("only an administrator can delete an instance-wide voice profile")
)

// DefaultMaxProfilesPerUser is how many profiles one non-administrator may own
// when the administrator sets no other limit (see WithUserLimits). The limit
// keeps a single account from filling the disk (each profile is capped by
// MaxAudioBytes per clip).
const DefaultMaxProfilesPerUser = 20

// DefaultMaxBytesPerUser is the total size of the reference audio one
// non-administrator may keep when the administrator sets no other limit. The
// count limit alone allows 20 profiles of 10 clips of 50 MiB each, so this caps
// the disk one account can fill.
const DefaultMaxBytesPerUser int64 = 100 * 1024 * 1024

// AudioMetadata describes the validated reference clip without exposing its
// filesystem location.
type AudioMetadata struct {
	DurationMilliseconds int64  `json:"duration_ms"`
	SampleRate           uint32 `json:"sample_rate"`
	Channels             uint16 `json:"channels"`
	BitDepth             uint16 `json:"bit_depth"`
	SizeBytes            int64  `json:"size_bytes"`
	MIMEType             string `json:"mime_type"`
	// SHA256 is set only by a check of a clip held in memory (the voice_profile
	// tool before a person confirms); the store does not fill it.
	SHA256 string `json:"sha256,omitempty"`
}

// ReferenceMetadata describes one ordered audio/transcript pair in a profile.
type ReferenceMetadata struct {
	Transcript string        `json:"transcript"`
	Audio      AudioMetadata `json:"audio"`
}

// Profile is the public, path-free representation of a saved cloned voice.
type Profile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Language    string `json:"language,omitempty"`
	Transcript  string `json:"transcript"`
	Voice       string `json:"voice"`
	// OwnerID is the user who created the profile. Empty means the profile
	// belongs to the instance: every user may use it and only an
	// administrator may delete it. Profiles stored before ownership existed
	// have no owner, so they stay instance-wide.
	OwnerID string `json:"owner_id,omitempty"`
	// CanDelete tells the caller whether it may delete the profile. It is
	// worked out for each caller (see Viewer) and never stored.
	CanDelete          bool                `json:"can_delete,omitempty"`
	ConsentConfirmedAt time.Time           `json:"consent_confirmed_at"`
	CreatedAt          time.Time           `json:"created_at"`
	UpdatedAt          time.Time           `json:"updated_at"`
	Audio              AudioMetadata       `json:"audio"`
	References         []ReferenceMetadata `json:"references,omitempty"`
}

// CreateInput contains the administrator-provided profile metadata.
type CreateInput struct {
	Name             string
	Description      string
	Language         string
	Transcript       string
	ConsentConfirmed bool
	// OwnerID is stored as the owner of the profile. Empty: instance-wide.
	OwnerID string
	// MaxOwned, when positive, refuses the profile if OwnerID already owns
	// that many. The count and the write happen under one lock.
	MaxOwned int
	// MaxOwnedBytes, when positive, refuses the profile if the audio of the
	// profiles OwnerID already owns, plus this profile's, exceeds it.
	MaxOwnedBytes int64
}

// ReferenceInput contains one reference clip and its exact transcript.
type ReferenceInput struct {
	Transcript string
	Audio      io.Reader
}

// Store persists voice profiles below one root-confined directory. A Store is
// safe for concurrent use.
type Store struct {
	baseDir  string
	leaseDir string
	initErr  error
	now      func() time.Time

	// maxProfilesPerUser and maxBytesPerUser limit what one non-administrator
	// may own. Zero means no limit.
	maxProfilesPerUser int
	maxBytesPerUser    int64

	initOnce sync.Once
	mu       sync.RWMutex
}

// StoreOption changes a Store that NewStore creates.
type StoreOption func(*Store)

// WithUserLimits sets how many profiles, and how many bytes of reference
// audio, one user who is not an administrator may own. Zero removes that
// limit; a negative value keeps the default. Administrators have no limit.
func WithUserLimits(maxProfiles int, maxBytes int64) StoreOption {
	return func(s *Store) {
		if maxProfiles >= 0 {
			s.maxProfilesPerUser = maxProfiles
		}
		if maxBytes >= 0 {
			s.maxBytesPerUser = maxBytes
		}
	}
}

// NewStore creates a profile store rooted at <dataPath>/voice-profiles. It
// performs no filesystem I/O; errors are reported by the first operation.
func NewStore(dataPath string, opts ...StoreOption) *Store {
	s := &Store{
		leaseDir:           filepath.Join(".leases", uuid.NewString()),
		now:                time.Now,
		maxProfilesPerUser: DefaultMaxProfilesPerUser,
		maxBytesPerUser:    DefaultMaxBytesPerUser,
	}
	for _, opt := range opts {
		opt(s)
	}
	if strings.TrimSpace(dataPath) == "" {
		s.initErr = errors.New("voiceprofile: data path is empty")
		return s
	}
	abs, err := filepath.Abs(filepath.Join(dataPath, DirectoryName))
	if err != nil {
		s.initErr = fmt.Errorf("voiceprofile: resolve data path: %w", err)
		return s
	}
	s.baseDir = abs
	return s
}

// Reference returns the stable value clients pass in TTSRequest.voice.
func Reference(id string) string {
	return referencePrefix + id
}

// IsReference reports whether value uses the saved-profile URI scheme. It is
// useful for distinguishing a malformed profile URI from a backend speaker
// ID before ParseReference validates the UUID.
func IsReference(value string) bool {
	return strings.HasPrefix(value, referencePrefix)
}

// ParseReference recognizes a saved-profile voice value. The bool is false
// for ordinary backend speaker IDs and paths, which remain backwards
// compatible.
func ParseReference(value string) (string, bool) {
	if !IsReference(value) {
		return "", false
	}
	id := strings.TrimPrefix(value, referencePrefix)
	if validateID(id) != nil {
		return "", false
	}
	return id, true
}

func (s *Store) initialize() error {
	s.initOnce.Do(func() {
		if s.initErr != nil {
			return
		}
		if err := os.MkdirAll(s.baseDir, 0o750); err != nil {
			s.initErr = fmt.Errorf("voiceprofile: create store: %w", err)
			return
		}
		root, err := os.OpenRoot(s.baseDir)
		if err != nil {
			s.initErr = fmt.Errorf("voiceprofile: open store: %w", err)
			return
		}
		defer func() { _ = root.Close() }()
		if err := root.MkdirAll(s.leaseDir, 0o700); err != nil {
			s.initErr = fmt.Errorf("voiceprofile: create lease directory: %w", err)
		}
	})
	return s.initErr
}

func (s *Store) openRoot() (*os.Root, error) {
	if err := s.initialize(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.baseDir)
	if err != nil {
		return nil, fmt.Errorf("voiceprofile: open store: %w", err)
	}
	return root, nil
}

// Create validates and atomically persists a profile and its WAV clip.
func (s *Store) Create(ctx context.Context, input CreateInput, audio io.Reader) (Profile, error) {
	return s.CreateWithReferences(ctx, input, []ReferenceInput{{Transcript: input.Transcript, Audio: audio}})
}

// CreateWithReferences validates and atomically persists an ordered set of
// reference clips. The first pair also populates the legacy Transcript and
// Audio fields so existing clients keep working.
func (s *Store) CreateWithReferences(ctx context.Context, input CreateInput, references []ReferenceInput) (Profile, error) {
	input = normalizeInput(input)
	if len(references) == 0 || len(references) > MaxReferences {
		return Profile{}, fmt.Errorf("%w: between 1 and %d references are required", ErrInvalidInput, MaxReferences)
	}
	for index := range references {
		references[index].Transcript = strings.TrimSpace(references[index].Transcript)
	}
	input.Transcript = references[0].Transcript
	if err := validateInput(input); err != nil {
		return Profile{}, err
	}
	for _, reference := range references {
		if reference.Audio == nil {
			return Profile{}, fmt.Errorf("%w: audio is required", ErrInvalidInput)
		}
		if reference.Transcript == "" || !utf8.ValidString(reference.Transcript) || utf8.RuneCountInString(reference.Transcript) > maxTranscriptRunes {
			return Profile{}, fmt.Errorf("%w: each transcript must be valid UTF-8, non-empty, and at most %d characters", ErrInvalidInput, maxTranscriptRunes)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	root, err := s.openRoot()
	if err != nil {
		return Profile{}, err
	}
	defer func() { _ = root.Close() }()

	var ownedBytes int64
	if input.OwnerID != "" && (input.MaxOwned > 0 || input.MaxOwnedBytes > 0) {
		owned, bytesUsed, err := countOwned(root, input.OwnerID)
		if err != nil {
			return Profile{}, err
		}
		if input.MaxOwned > 0 && owned >= input.MaxOwned {
			return Profile{}, fmt.Errorf("%w: at most %d profiles per user", ErrQuotaExceeded, input.MaxOwned)
		}
		ownedBytes = bytesUsed
	}

	id := uuid.NewString()
	tempDir := ".creating-" + uuid.NewString()
	if err := root.Mkdir(tempDir, 0o700); err != nil {
		return Profile{}, fmt.Errorf("voiceprofile: create temporary profile: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = root.RemoveAll(tempDir)
		}
	}()

	referenceMetadata := make([]ReferenceMetadata, 0, len(references))
	for index, reference := range references {
		audioPath := filepath.Join(tempDir, referenceAudioFileName(index))
		dst, err := root.OpenFile(audioPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return Profile{}, fmt.Errorf("voiceprofile: create reference audio: %w", err)
		}
		written, copyErr := copyWithContext(ctx, dst, io.LimitReader(reference.Audio, MaxAudioBytes+1))
		if syncErr := dst.Sync(); copyErr == nil && syncErr != nil {
			copyErr = syncErr
		}
		if closeErr := dst.Close(); copyErr == nil && closeErr != nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return Profile{}, fmt.Errorf("voiceprofile: store reference audio: %w", copyErr)
		}
		if written > MaxAudioBytes {
			return Profile{}, ErrAudioTooLarge
		}
		if input.OwnerID != "" && input.MaxOwnedBytes > 0 {
			ownedBytes += written
			if ownedBytes > input.MaxOwnedBytes {
				return Profile{}, fmt.Errorf("%w: at most %d MiB of audio per user", ErrQuotaExceeded, input.MaxOwnedBytes>>20)
			}
		}
		storedAudio, err := root.Open(audioPath)
		if err != nil {
			return Profile{}, fmt.Errorf("voiceprofile: reopen reference audio: %w", err)
		}
		audioMeta, validateErr := validateWAV(storedAudio, written)
		_ = storedAudio.Close()
		if validateErr != nil {
			return Profile{}, validateErr
		}
		referenceMetadata = append(referenceMetadata, ReferenceMetadata{Transcript: reference.Transcript, Audio: audioMeta})
	}

	now := s.now().UTC()
	profile := Profile{
		ID:                 id,
		Name:               input.Name,
		Description:        input.Description,
		Language:           input.Language,
		Transcript:         input.Transcript,
		OwnerID:            input.OwnerID,
		Voice:              Reference(id),
		ConsentConfirmedAt: now,
		CreatedAt:          now,
		UpdatedAt:          now,
		Audio:              referenceMetadata[0].Audio,
		References:         referenceMetadata,
	}
	if err := writeJSON(root, filepath.Join(tempDir, metadataFileName), profile); err != nil {
		return Profile{}, err
	}
	if err := root.Rename(tempDir, id); err != nil {
		return Profile{}, fmt.Errorf("voiceprofile: commit profile: %w", err)
	}
	committed = true
	_ = syncDirectory(root)
	return profile, nil
}

func referenceAudioFileName(index int) string {
	if index == 0 {
		return audioFileName
	}
	return fmt.Sprintf("reference-%d.wav", index+1)
}

// List returns every readable profile, newest first. One damaged entry is
// skipped and logged rather than making the entire library unavailable.
func (s *Store) List(_ context.Context) ([]Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	root, err := s.openRoot()
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("voiceprofile: list store: %w", err)
	}
	profiles := make([]Profile, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || validateID(entry.Name()) != nil {
			continue
		}
		profile, err := readProfile(root, entry.Name())
		if err != nil {
			xlog.Warn("Skipping unreadable voice profile", "id", entry.Name(), "error", err)
			continue
		}
		profiles = append(profiles, profile)
	}
	sort.Slice(profiles, func(i, j int) bool {
		if profiles[i].UpdatedAt.Equal(profiles[j].UpdatedAt) {
			return profiles[i].Name < profiles[j].Name
		}
		return profiles[i].UpdatedAt.After(profiles[j].UpdatedAt)
	})
	return profiles, nil
}

// Get returns one profile by opaque UUID.
func (s *Store) Get(_ context.Context, id string) (Profile, error) {
	if err := validateID(id); err != nil {
		return Profile{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	root, err := s.openRoot()
	if err != nil {
		return Profile{}, err
	}
	defer func() { _ = root.Close() }()
	return readProfile(root, id)
}

// OpenAudio opens a profile's reference clip for authenticated preview.
func (s *Store) OpenAudio(_ context.Context, id string) (*os.File, Profile, error) {
	if err := validateID(id); err != nil {
		return nil, Profile{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	root, err := s.openRoot()
	if err != nil {
		return nil, Profile{}, err
	}
	defer func() { _ = root.Close() }()
	profile, err := readProfile(root, id)
	if err != nil {
		return nil, Profile{}, err
	}
	file, err := root.Open(filepath.Join(id, audioFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Profile{}, ErrNotFound
	}
	if err != nil {
		return nil, Profile{}, fmt.Errorf("voiceprofile: open reference audio: %w", err)
	}
	return file, profile, nil
}

// LeaseAudio creates a request-scoped hard link to the immutable clip. This
// keeps an in-flight local or remote-worker synthesis safe if an administrator
// deletes the library entry concurrently. The caller must invoke release.
func (s *Store) LeaseAudio(ctx context.Context, id string) (Profile, string, func(), error) {
	profile, paths, release, err := s.LeaseAudios(ctx, id)
	if err != nil {
		return Profile{}, "", nil, err
	}
	return profile, paths[0], release, nil
}

// LeaseAudios creates request-scoped links for every ordered profile reference.
func (s *Store) LeaseAudios(_ context.Context, id string) (Profile, []string, func(), error) {
	if err := validateID(id); err != nil {
		return Profile{}, nil, nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	root, err := s.openRoot()
	if err != nil {
		return Profile{}, nil, nil, err
	}
	defer func() { _ = root.Close() }()

	profile, err := readProfile(root, id)
	if err != nil {
		return Profile{}, nil, nil, err
	}
	leases := make([]string, 0, len(profile.References))
	paths := make([]string, 0, len(profile.References))
	for index := range profile.References {
		source := filepath.Join(id, referenceAudioFileName(index))
		lease := filepath.Join(s.leaseDir, uuid.NewString()+".wav")
		if err := root.Link(source, lease); err != nil {
			if err := copyWithinRoot(root, source, lease); err != nil {
				for _, created := range leases {
					_ = root.Remove(created)
				}
				return Profile{}, nil, nil, fmt.Errorf("voiceprofile: lease reference audio: %w", err)
			}
		}
		leases = append(leases, lease)
		paths = append(paths, filepath.Join(s.baseDir, lease))
	}

	var once sync.Once
	release := func() {
		once.Do(func() {
			leaseRoot, openErr := s.openRoot()
			if openErr != nil {
				xlog.Warn("Failed to open voice profile store while releasing audio lease", "error", openErr)
				return
			}
			defer func() { _ = leaseRoot.Close() }()
			for _, lease := range leases {
				if removeErr := leaseRoot.Remove(lease); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
					xlog.Warn("Failed to release voice profile audio", "error", removeErr)
				}
			}
		})
	}
	return profile, paths, release, nil
}

// Delete removes one profile. Existing audio leases remain valid until their
// synthesis requests complete.
//
// Delete ignores ownership; callers that act for a user use DeleteFor.
func (s *Store) Delete(ctx context.Context, id string) error {
	return s.deleteIf(ctx, id, nil)
}

// deleteIf removes a profile when check is nil or accepts it; the error of
// check is returned and the profile stays.
func (s *Store) deleteIf(_ context.Context, id string, check func(Profile) error) error {
	if err := validateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Stat(id); errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("voiceprofile: stat profile: %w", err)
	}
	if check != nil {
		profile, err := readProfile(root, id)
		if err != nil {
			return err
		}
		if err := check(profile); err != nil {
			return err
		}
	}
	if err := root.RemoveAll(id); err != nil {
		return fmt.Errorf("voiceprofile: delete profile: %w", err)
	}
	_ = syncDirectory(root)
	return nil
}

// Close removes this process's empty request-lease directory. Profiles are
// persistent and are never removed by Close.
func (s *Store) Close() error {
	if s == nil || s.baseDir == "" {
		return nil
	}
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.RemoveAll(s.leaseDir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("voiceprofile: remove lease directory: %w", err)
	}
	return nil
}

// countOwned counts the profiles of one owner and the bytes of their audio. An
// unreadable entry is not counted, as List skips it.
func countOwned(root *os.Root, owner string) (int, int64, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, 0, fmt.Errorf("voiceprofile: list store: %w", err)
	}
	n := 0
	var total int64
	for _, entry := range entries {
		if !entry.IsDir() || validateID(entry.Name()) != nil {
			continue
		}
		if p, err := readProfile(root, entry.Name()); err == nil && p.OwnerID == owner {
			n++
			if len(p.References) > 0 {
				for _, r := range p.References {
					total += r.Audio.SizeBytes
				}
			} else {
				total += p.Audio.SizeBytes
			}
		}
	}
	return n, total, nil
}

func normalizeInput(input CreateInput) CreateInput {
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	input.Language = strings.TrimSpace(input.Language)
	input.Transcript = strings.TrimSpace(input.Transcript)
	return input
}

func validateInput(input CreateInput) error {
	if input.Name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if !utf8.ValidString(input.Name) || utf8.RuneCountInString(input.Name) > maxNameRunes {
		return fmt.Errorf("%w: name must be valid UTF-8 and at most %d characters", ErrInvalidInput, maxNameRunes)
	}
	if !utf8.ValidString(input.Description) || utf8.RuneCountInString(input.Description) > maxDescriptionRunes {
		return fmt.Errorf("%w: description must be valid UTF-8 and at most %d characters", ErrInvalidInput, maxDescriptionRunes)
	}
	if !utf8.ValidString(input.Language) || utf8.RuneCountInString(input.Language) > maxLanguageRunes {
		return fmt.Errorf("%w: language must be valid UTF-8 and at most %d characters", ErrInvalidInput, maxLanguageRunes)
	}
	if input.Transcript == "" {
		return fmt.Errorf("%w: transcript is required", ErrInvalidInput)
	}
	if !utf8.ValidString(input.Transcript) || utf8.RuneCountInString(input.Transcript) > maxTranscriptRunes {
		return fmt.Errorf("%w: transcript must be valid UTF-8 and at most %d characters", ErrInvalidInput, maxTranscriptRunes)
	}
	if !input.ConsentConfirmed {
		return ErrConsentRequired
	}
	return nil
}

func validateID(id string) error {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return fmt.Errorf("%w: invalid id", ErrInvalidInput)
	}
	return nil
}

// InspectWAV validates a reference clip held in memory with the same rules as
// the store applies at create time and returns its metadata. A caller uses it
// to reject a bad clip before it asks a person to confirm.
func InspectWAV(data []byte) (AudioMetadata, error) {
	return validateWAV(bytes.NewReader(data), int64(len(data)))
}

func validateWAV(file io.ReadSeeker, size int64) (AudioMetadata, error) {
	decoder := wav.NewDecoder(file)
	if !decoder.IsValidFile() {
		return AudioMetadata{}, ErrUnsupportedWAV
	}
	duration, err := decoder.Duration()
	if err != nil {
		return AudioMetadata{}, fmt.Errorf("%w: cannot read duration: %v", ErrUnsupportedWAV, err)
	}
	if decoder.WavAudioFormat != 1 || decoder.BitDepth != 16 {
		return AudioMetadata{}, fmt.Errorf("%w: expected 16-bit PCM", ErrUnsupportedWAV)
	}
	if decoder.NumChans < 1 || decoder.NumChans > 2 {
		return AudioMetadata{}, fmt.Errorf("%w: expected mono or stereo audio", ErrUnsupportedWAV)
	}
	if decoder.SampleRate < 8000 || decoder.SampleRate > 192000 {
		return AudioMetadata{}, fmt.Errorf("%w: sample rate must be between 8 kHz and 192 kHz", ErrUnsupportedWAV)
	}
	if duration < MinAudioDuration || duration > MaxAudioDuration {
		return AudioMetadata{}, fmt.Errorf("%w: duration must be between %s and %s", ErrInvalidInput, MinAudioDuration, MaxAudioDuration)
	}
	return AudioMetadata{
		DurationMilliseconds: duration.Milliseconds(),
		SampleRate:           decoder.SampleRate,
		Channels:             decoder.NumChans,
		BitDepth:             decoder.BitDepth,
		SizeBytes:            size,
		MIMEType:             "audio/wav",
	}, nil
}

func readProfile(root *os.Root, id string) (Profile, error) {
	raw, err := root.ReadFile(filepath.Join(id, metadataFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, fmt.Errorf("voiceprofile: read profile metadata: %w", err)
	}
	var profile Profile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return Profile{}, fmt.Errorf("voiceprofile: decode profile metadata: %w", err)
	}
	if profile.ID != id {
		return Profile{}, errors.New("voiceprofile: metadata id does not match directory")
	}
	profile.Voice = Reference(id)
	profile.CanDelete = false
	if len(profile.References) == 0 {
		profile.References = []ReferenceMetadata{{Transcript: profile.Transcript, Audio: profile.Audio}}
	}
	return profile, nil
}

func writeJSON(root *os.Root, name string, value any) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("voiceprofile: create metadata: %w", err)
	}
	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(true)
	encodeErr := encoder.Encode(value)
	if syncErr := file.Sync(); encodeErr == nil && syncErr != nil {
		encodeErr = syncErr
	}
	if closeErr := file.Close(); encodeErr == nil && closeErr != nil {
		encodeErr = closeErr
	}
	if encodeErr != nil {
		return fmt.Errorf("voiceprofile: write metadata: %w", encodeErr)
	}
	return nil
}

func copyWithinRoot(root *os.Root, source, destination string) error {
	src, err := root.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := root.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, src)
	if syncErr := dst.Sync(); copyErr == nil && syncErr != nil {
		copyErr = syncErr
	}
	if closeErr := dst.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = root.Remove(destination)
	}
	return copyErr
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 32*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			m, writeErr := dst.Write(buf[:n])
			written += int64(m)
			if writeErr != nil {
				return written, writeErr
			}
			if m != n {
				return written, io.ErrShortWrite
			}
		}
		if errors.Is(readErr, io.EOF) {
			return written, nil
		}
		if readErr != nil {
			return written, readErr
		}
	}
}

func syncDirectory(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}
