package nodes

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/services/storage"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

const stagedInputReleaseTimeout = 30 * time.Second

// FileStagingClient wraps a grpc.Backend to transparently handle file transfer
// for distributed mode. Input files are staged on the backend node before the
// gRPC call. Output files are retrieved from the backend after the call.
//
// Uses the FileStager interface — agnostic to transport (S3+NATS or gRPC).
// The caller gets a grpc.Backend that behaves identically to a local one —
// no changes needed in core/backend/*.go.
//
// Methods that require no file staging are inherited from the embedded
// grpc.Backend; only methods with staging logic are overridden below.
type FileStagingClient struct {
	grpc.Backend // embedded for pass-through of non-staging methods
	stager       FileStager
	nodeID       string
	inputRoots   []string

	mu              sync.RWMutex
	remoteModelPath string // set during LoadModel from staged ModelPath
}

// Unwrap returns the client that this one decorates, so that a caller can ask it
// why a dial failed. See grpc.BackendUnwrapper.
func (c *FileStagingClient) Unwrap() grpc.Backend { return c.Backend }

type ttsReference struct {
	Audio string `json:"audio"`
	Text  string `json:"text"`
}

func (f *FileStagingClient) stageTTSReferences(ctx context.Context, lifecycle *stagedInputLifecycle, in *pb.TTSRequest) error {
	raw := in.Params["multi_reference_cond"]
	if raw == "" {
		return nil
	}
	var references []ttsReference
	if err := json.Unmarshal([]byte(raw), &references); err != nil {
		return fmt.Errorf("decode TTS references: %w", err)
	}
	for index := range references {
		if !isFilePath(references[index].Audio) {
			continue
		}
		backendPath, err := f.stageInputFile(ctx, lifecycle, references[index].Audio, "inputs")
		if err != nil {
			return fmt.Errorf("staging TTS reference %d: %w", index+1, err)
		}
		references[index].Audio = backendPath
	}
	encoded, err := json.Marshal(references)
	if err != nil {
		return fmt.Errorf("encode TTS references: %w", err)
	}
	in.Params["multi_reference_cond"] = string(encoded)
	return nil
}

// NewFileStagingClient creates a new file staging wrapper. inputRoots are the
// directories whose files may be sent to the node as request inputs, in
// addition to the temporary directory of this process.
func NewFileStagingClient(inner grpc.Backend, stager FileStager, nodeID string, inputRoots ...string) *FileStagingClient {
	return &FileStagingClient{
		Backend:    inner,
		stager:     stager,
		nodeID:     nodeID,
		inputRoots: inputRoots,
	}
}

// requestID generates a unique ID for ephemeral file keys.
func requestID() string {
	return uuid.NewString()
}

type stagedInputLifecycle struct {
	client    *FileStagingClient
	requestID string
	keys      []string
	seen      map[string]struct{}
}

func (f *FileStagingClient) newStagedInputLifecycle() *stagedInputLifecycle {
	return &stagedInputLifecycle{
		client:    f,
		requestID: requestID(),
		keys:      []string{},
		seen:      map[string]struct{}{},
	}
}

func (l *stagedInputLifecycle) track(key string) {
	if _, ok := l.seen[key]; ok {
		return
	}
	l.seen[key] = struct{}{}
	l.keys = append(l.keys, key)
}

func (l *stagedInputLifecycle) release() {
	if len(l.keys) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), stagedInputReleaseTimeout)
	defer cancel()
	if releaser, ok := l.client.stager.(RequestFileReleaser); ok {
		if err := releaser.ReleaseRemoteRequest(ctx, l.client.nodeID, l.requestID, l.keys); err != nil {
			xlog.Warn("Failed to release staged request inputs", "node", l.client.nodeID, "requestID", l.requestID, "keyCount", len(l.keys), "error", err)
		}
		return
	}
	for _, key := range l.keys {
		if err := l.client.stager.ReleaseRemote(ctx, l.client.nodeID, key); err != nil {
			xlog.Warn("Failed to release staged input", "node", l.client.nodeID, "key", key, "error", err)
		}
	}
}

// stageInputFile uploads a request input to the remote node via the FileStager.
// Only a file below the input roots, or one that the operator chose (see
// WithOperatorInput), is sent.
func (f *FileStagingClient) stageInputFile(
	ctx context.Context,
	lifecycle *stagedInputLifecycle,
	localPath,
	category string,
) (string, error) {
	localPath, err := f.resolveInput(ctx, localPath)
	if err != nil {
		return "", err
	}
	return f.uploadInputFile(ctx, lifecycle, localPath, category)
}

// uploadInputFile is stageInputFile without the check of the location.
func (f *FileStagingClient) uploadInputFile(
	ctx context.Context,
	lifecycle *stagedInputLifecycle,
	localPath,
	category string,
) (string, error) {
	basename := filepath.Base(localPath)
	key := storage.EphemeralKey(lifecycle.requestID, category, basename)
	lifecycle.track(key)

	remotePath, err := f.stager.EnsureRemote(ctx, f.nodeID, localPath, key)
	if err != nil {
		return "", fmt.Errorf("staging input file: %w", err)
	}

	return remotePath, nil
}

// allocRemoteOutput allocates the worker-side file that a backend writes one
// output to. The returned release removes it from the worker; the caller
// defers it, so it runs after the output was fetched and also when the call
// failed. Without the release every output stayed on the worker's disk for
// as long as the worker lived.
func (f *FileStagingClient) allocRemoteOutput(ctx context.Context) (string, func(), error) {
	remotePath, err := f.stager.AllocRemoteTemp(ctx, f.nodeID)
	if err != nil {
		return "", func() {}, err
	}
	return remotePath, func() { f.releaseRemoteOutputs(remotePath) }, nil
}

// releaseRemoteOutputs removes output files allocated on the worker. A stager
// or a worker that cannot release them leaves them to the worker's age-based
// sweep, so a failure is only logged.
func (f *FileStagingClient) releaseRemoteOutputs(remotePaths ...string) {
	releaser, ok := f.stager.(RemoteTempReleaser)
	if !ok {
		xlog.Warn("The file stager cannot release output files; they stay on the worker until its sweep removes them",
			"node", f.nodeID, "stager", fmt.Sprintf("%T", f.stager))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stagedInputReleaseTimeout)
	defer cancel()
	for _, remotePath := range remotePaths {
		if remotePath == "" {
			continue
		}
		if err := releaser.ReleaseRemoteTemp(ctx, f.nodeID, remotePath); err != nil {
			xlog.Debug("Failed to release an output file on the worker; the worker's sweep removes it later",
				"node", f.nodeID, "path", remotePath, "error", err)
		}
	}
}

// retrieveOutputFile retrieves an output file from the backend to a local path.
func (f *FileStagingClient) retrieveOutputFile(ctx context.Context, backendPath, frontendDst string) error {
	return f.stager.FetchRemote(ctx, f.nodeID, backendPath, frontendDst)
}

// --- grpc.Backend overrides (methods with file staging logic) ---

// depthExportAnchor is a placeholder file staged only to get a request directory on
// the worker, which the depth backend then writes its exports into.
const depthExportAnchor = ".export-anchor"

// Depth brings the exports of a depth request back to the frontend. The
// backend writes them, including a COLMAP directory, below in.Dst, so Dst is
// rewritten to a per-request staging directory and everything found there is
// fetched into the frontend directory under the same relative names.
func (f *FileStagingClient) Depth(ctx context.Context, in *pb.DepthRequest, opts ...ggrpc.CallOption) (*pb.DepthResponse, error) {
	frontendDir := in.Dst
	if frontendDir == "" || len(in.Exports) == 0 {
		return f.Backend.Depth(ctx, in, opts...)
	}
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.DepthRequest)

	anchorDir, err := os.MkdirTemp("", "depth-export-anchor-*")
	if err != nil {
		return nil, fmt.Errorf("preparing depth export directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(anchorDir) }()
	anchor := filepath.Join(anchorDir, depthExportAnchor)
	if err := os.WriteFile(anchor, []byte("\n"), 0o600); err != nil {
		return nil, fmt.Errorf("preparing depth export directory: %w", err)
	}
	remoteAnchor, err := f.stageInputFile(ctx, lifecycle, anchor, "depth-exports")
	if err != nil {
		return nil, fmt.Errorf("allocating depth export directory: %w", err)
	}
	remoteDir := remoteDirOf(remoteAnchor)
	keyDir := path.Dir(storage.EphemeralKey(lifecycle.requestID, "depth-exports", depthExportAnchor))
	in.Dst = remoteDir

	result, err := f.Backend.Depth(ctx, in, opts...)
	if err != nil {
		return result, err
	}

	remotePaths := result.GetExportPaths()
	localPaths := make([]string, 0, len(remotePaths))
	for _, remotePath := range remotePaths {
		// The worker reports the path, so it must stay below the directory it
		// was given before it names a file on either side.
		rel, ok := remoteRel(remoteDir, remotePath)
		if !ok {
			return nil, fmt.Errorf("depth export %q is outside the export directory", remotePath)
		}
		localPath := filepath.Join(frontendDir, filepath.FromSlash(rel))
		if err := f.retrieveDepthExport(ctx, keyDir+"/"+rel, remotePath, localPath); err != nil {
			return nil, fmt.Errorf("retrieving depth export %q: %w", rel, err)
		}
		localPaths = append(localPaths, localPath)
	}
	result.ExportPaths = localPaths
	return result, nil
}

// retrieveDepthExport fetches one export, which is a file or a directory.
func (f *FileStagingClient) retrieveDepthExport(ctx context.Context, key, remotePath, localPath string) error {
	files, listErr := f.stager.ListRemoteDir(ctx, f.nodeID, key)
	// A plain file cannot be listed, or lists as itself (".").
	if listErr != nil || len(files) == 0 || (len(files) == 1 && files[0] == ".") {
		if err := f.retrieveOutputFile(ctx, remotePath, localPath); err != nil {
			return err
		}
		// A directory fetched as a file arrives empty. No export is empty.
		info, err := os.Stat(localPath)
		if err != nil {
			return err
		}
		if info.Size() == 0 {
			return errors.Join(errors.New("fetched an empty file"), listErr)
		}
		return nil
	}
	for _, name := range files {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("invalid file name %q", name)
		}
		if err := f.retrieveOutputFile(ctx, remoteJoin(remotePath, name), filepath.Join(localPath, filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	return nil
}

func (f *FileStagingClient) LoadModel(ctx context.Context, in *pb.ModelOptions, opts ...ggrpc.CallOption) (*pb.Result, error) {
	// Capture the remote ModelPath so TTS/TTSStream can translate model file paths.
	// By the time LoadModel is called, stageModelFiles has already rewritten ModelPath
	// to the worker's absolute path (e.g. "/models/voice-it-paola-medium").
	if in.ModelPath != "" {
		f.mu.Lock()
		f.remoteModelPath = in.ModelPath
		f.mu.Unlock()
	}
	return f.Backend.LoadModel(ctx, in, opts...)
}

// translateModelPath converts a frontend model file path to the remote worker path.
// The frontend constructs paths like filepath.Join(loader.ModelPath, model) = "/models/model.onnx",
// but on the worker the file is under the staging namespace (e.g. "/models/tracking-key/model.onnx").
// Returns the original path unchanged if no translation is possible.
func (f *FileStagingClient) translateModelPath(frontendPath string) string {
	f.mu.RLock()
	rmp := f.remoteModelPath
	f.mu.RUnlock()
	if rmp == "" || frontendPath == "" {
		return frontendPath
	}
	// Use the basename of the frontend path joined with the remote ModelPath
	return remoteJoin(rmp, filepath.Base(frontendPath))
}

func (f *FileStagingClient) Predict(ctx context.Context, in *pb.PredictOptions, opts ...ggrpc.CallOption) (*pb.Reply, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.PredictOptions)
	var err error
	in, err = f.stageMultimodalInputs(ctx, lifecycle, in)
	if err != nil {
		return nil, err
	}
	return f.Backend.Predict(ctx, in, opts...)
}

func (f *FileStagingClient) PredictStream(ctx context.Context, in *pb.PredictOptions, fn func(reply *pb.Reply), opts ...ggrpc.CallOption) error {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.PredictOptions)
	var err error
	in, err = f.stageMultimodalInputs(ctx, lifecycle, in)
	if err != nil {
		return err
	}
	return f.Backend.PredictStream(ctx, in, fn, opts...)
}

func (f *FileStagingClient) GenerateImage(ctx context.Context, in *pb.GenerateImageRequest, opts ...ggrpc.CallOption) (*pb.Result, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.GenerateImageRequest)

	// Stage input source image if present
	if in.Src != "" && isFilePath(in.Src) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Src, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging image src: %w", err)
		}
		in.Src = backendPath
	}

	// Stage reference images
	for i, img := range in.RefImages {
		if isFilePath(img) {
			backendPath, err := f.stageInputFile(ctx, lifecycle, img, "inputs")
			if err != nil {
				return nil, fmt.Errorf("staging ref image: %w", err)
			}
			in.RefImages[i] = backendPath
		}
	}

	// Handle output destination
	frontendDst := in.Dst
	if frontendDst != "" {
		tmpPath, release, err := f.allocRemoteOutput(ctx)
		if err != nil {
			return nil, fmt.Errorf("allocating temp for image output: %w", err)
		}
		defer release()
		in.Dst = tmpPath
	}

	result, err := f.Backend.GenerateImage(ctx, in, opts...)
	if err != nil {
		return result, err
	}

	// Retrieve output
	if frontendDst != "" && in.Dst != frontendDst {
		if err := f.retrieveOutputFile(ctx, in.Dst, frontendDst); err != nil {
			xlog.Warn("Failed to retrieve generated image", "error", err)
		}
	}

	return result, nil
}

func (f *FileStagingClient) GenerateVideo(ctx context.Context, in *pb.GenerateVideoRequest, opts ...ggrpc.CallOption) (*pb.Result, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.GenerateVideoRequest)

	// Stage start/end images and optional audio conditioning.
	if in.StartImage != "" && isFilePath(in.StartImage) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.StartImage, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging start image: %w", err)
		}
		in.StartImage = backendPath
	}
	if in.EndImage != "" && isFilePath(in.EndImage) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.EndImage, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging end image: %w", err)
		}
		in.EndImage = backendPath
	}
	if in.Audio != "" && isFilePath(in.Audio) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Audio, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging video audio: %w", err)
		}
		in.Audio = backendPath
	}
	if err := f.stageVideoReferences(ctx, lifecycle, in); err != nil {
		return nil, err
	}

	// Handle output destination
	frontendDst := in.Dst
	if frontendDst != "" {
		tmpPath, release, err := f.allocRemoteOutput(ctx)
		if err != nil {
			return nil, fmt.Errorf("allocating temp for video output: %w", err)
		}
		defer release()
		in.Dst = tmpPath
	}

	result, err := f.Backend.GenerateVideo(ctx, in, opts...)
	if err != nil {
		return result, err
	}

	if frontendDst != "" && in.Dst != frontendDst {
		if err := f.retrieveOutputFile(ctx, in.Dst, frontendDst); err != nil {
			xlog.Warn("Failed to retrieve generated video", "error", err)
		}
	}

	return result, nil
}

// stageVideoReferences stages the reference conditioning inputs of a video
// request (ref_images, ref_audios and ref_videos) and rewrites the request to
// the worker-side paths. A reference video is a directory of frames: every
// frame goes to the same worker directory, in file-name order, because the
// backend reads that directory in lexicographic order. The request must be a
// private copy; it is modified in place.
func (f *FileStagingClient) stageVideoReferences(ctx context.Context, lifecycle *stagedInputLifecycle, in *pb.GenerateVideoRequest) error {
	// The same local file listed twice is uploaded once.
	staged := map[string]string{}
	stage := func(localPath string) (string, error) {
		if remote, ok := staged[localPath]; ok {
			return remote, nil
		}
		remote, err := f.stageInputFile(ctx, lifecycle, localPath, "inputs")
		if err != nil {
			return "", err
		}
		staged[localPath] = remote
		return remote, nil
	}

	for i, img := range in.RefImages {
		if !isFilePath(img) {
			continue
		}
		remote, err := stage(img)
		if err != nil {
			return fmt.Errorf("staging video reference image %d: %w", i+1, err)
		}
		in.RefImages[i] = remote
	}
	for i, audio := range in.RefAudios {
		if !isFilePath(audio) {
			continue
		}
		remote, err := stage(audio)
		if err != nil {
			return fmt.Errorf("staging video reference audio %d: %w", i+1, err)
		}
		in.RefAudios[i] = remote
	}
	for i, video := range in.RefVideos {
		if video == nil {
			continue
		}
		if video.FramesDir != "" {
			remoteDir, err := f.stageFramesDirectory(ctx, lifecycle, video.FramesDir, fmt.Sprintf("video-ref-frames-%d", i))
			if err != nil {
				return fmt.Errorf("staging video reference %d frames: %w", i+1, err)
			}
			video.FramesDir = remoteDir
		}
		if isFilePath(video.Audio) {
			remote, err := stage(video.Audio)
			if err != nil {
				return fmt.Errorf("staging video reference %d audio: %w", i+1, err)
			}
			video.Audio = remote
		}
	}
	return nil
}

// stageFramesDirectory uploads the files of a local directory under one
// category, so they land together in one directory on the worker, and returns
// that worker directory. Ephemeral keys have no nesting, so the directory is
// flat; subdirectories are not part of a frame set and are skipped.
func (f *FileStagingClient) stageFramesDirectory(ctx context.Context, lifecycle *stagedInputLifecycle, localDir, category string) (string, error) {
	entries, err := os.ReadDir(localDir)
	if err != nil {
		return "", fmt.Errorf("reading frames directory: %w", err)
	}
	remoteDir := ""
	for _, entry := range entries { // os.ReadDir sorts by file name
		if !entry.Type().IsRegular() {
			continue
		}
		remote, err := f.stageInputFile(ctx, lifecycle, filepath.Join(localDir, entry.Name()), category)
		if err != nil {
			return "", err
		}
		remoteDir = remoteDirOf(remote)
	}
	if remoteDir == "" {
		return "", fmt.Errorf("frames directory has no files")
	}
	return remoteDir, nil
}

func (f *FileStagingClient) Animate3D(ctx context.Context, in *pb.Animate3DRequest, opts ...ggrpc.CallOption) (*pb.Result, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.Animate3DRequest)
	for name, input := range in.Inputs {
		if input == nil || input.Type == "text" || !isFilePath(input.Data) {
			continue
		}
		path, err := f.stageInputFile(ctx, lifecycle, input.Data, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging animation input %q: %w", name, err)
		}
		input.Data = path
	}
	frontendDst := in.Dst
	if frontendDst != "" {
		path, release, err := f.allocRemoteOutput(ctx)
		if err != nil {
			return nil, fmt.Errorf("allocating animation output: %w", err)
		}
		defer release()
		in.Dst = path
	}
	result, err := f.Backend.Animate3D(ctx, in, opts...)
	if err != nil {
		return result, err
	}
	if frontendDst != "" && in.Dst != frontendDst {
		if err := f.retrieveOutputFile(ctx, in.Dst, frontendDst); err != nil {
			return result, fmt.Errorf("retrieving animation: %w", err)
		}
	}
	return result, nil
}

func (f *FileStagingClient) Generate3D(ctx context.Context, in *pb.Generate3DRequest, opts ...ggrpc.CallOption) (*pb.Result, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.Generate3DRequest)

	// Stage the conditioning image or existing GLB used by 3D post-processing.
	if in.Src != "" && isFilePath(in.Src) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Src, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging 3D input asset: %w", err)
		}
		in.Src = backendPath
	}

	// Handle output destination
	frontendDst := in.Dst
	if frontendDst != "" {
		tmpPath, release, err := f.allocRemoteOutput(ctx)
		if err != nil {
			return nil, fmt.Errorf("allocating temp for 3D output: %w", err)
		}
		defer release()
		in.Dst = tmpPath
	}

	result, err := f.Backend.Generate3D(ctx, in, opts...)
	if err != nil {
		return result, err
	}

	if frontendDst != "" && in.Dst != frontendDst {
		if err := f.retrieveOutputFile(ctx, in.Dst, frontendDst); err != nil {
			return result, fmt.Errorf("retrieving generated 3D asset: %w", err)
		}
	}

	return result, nil
}

func (f *FileStagingClient) TTS(ctx context.Context, in *pb.TTSRequest, opts ...ggrpc.CallOption) (*pb.Result, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.TTSRequest)

	// Translate model path from frontend to remote worker path.
	// The model and its companion files (e.g. .onnx.json) were already staged
	// during LoadModel, so we just need to point to the correct remote location.
	if in.Model != "" && isFilePath(in.Model) {
		in.Model = f.translateModelPath(in.Model)
	}
	// Voice may be a named backend speaker or a request-scoped reference WAV.
	// Only path-shaped values are staged; speaker IDs pass through unchanged.
	// The location is not checked: the model configuration may name any file,
	// and the endpoints accept a path as voice only from an administrator.
	if in.Voice != "" && isFilePath(in.Voice) {
		backendPath, err := f.uploadInputFile(ctx, lifecycle, in.Voice, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging TTS voice reference: %w", err)
		}
		in.Voice = backendPath
	}
	if err := f.stageTTSReferences(ctx, lifecycle, in); err != nil {
		return nil, err
	}

	// Handle output destination
	frontendDst := in.Dst
	if frontendDst != "" {
		tmpPath, release, err := f.allocRemoteOutput(ctx)
		if err != nil {
			return nil, fmt.Errorf("allocating temp for TTS output: %w", err)
		}
		defer release()
		in.Dst = tmpPath
	}

	result, err := f.Backend.TTS(ctx, in, opts...)
	if err != nil {
		return result, err
	}

	// A failed synthesis wrote nothing worth fetching: fetching the empty
	// output would only leave an empty file on the frontend.
	if frontendDst != "" && in.Dst != frontendDst && (result == nil || result.Success) {
		if err := f.retrieveOutputFile(ctx, in.Dst, frontendDst); err != nil {
			xlog.Warn("Failed to retrieve TTS output", "error", err)
		}
	}

	return result, nil
}

func (f *FileStagingClient) TTSStream(ctx context.Context, in *pb.TTSRequest, fn func(*pb.Reply), opts ...ggrpc.CallOption) error {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.TTSRequest)

	// Model path and voice are handled as in TTS above.
	if in.Model != "" && isFilePath(in.Model) {
		in.Model = f.translateModelPath(in.Model)
	}
	if in.Voice != "" && isFilePath(in.Voice) {
		backendPath, err := f.uploadInputFile(ctx, lifecycle, in.Voice, "inputs")
		if err != nil {
			return fmt.Errorf("staging streaming TTS voice reference: %w", err)
		}
		in.Voice = backendPath
	}
	if err := f.stageTTSReferences(ctx, lifecycle, in); err != nil {
		return err
	}

	return f.Backend.TTSStream(ctx, in, fn, opts...)
}

func (f *FileStagingClient) SoundGeneration(ctx context.Context, in *pb.SoundGenerationRequest, opts ...ggrpc.CallOption) (*pb.Result, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.SoundGenerationRequest)

	// Stage input source
	if in.Src != nil && *in.Src != "" && isFilePath(*in.Src) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, *in.Src, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging sound src: %w", err)
		}
		in.Src = &backendPath
	}

	// Handle output destination
	frontendDst := in.Dst
	if frontendDst != "" {
		tmpPath, release, err := f.allocRemoteOutput(ctx)
		if err != nil {
			return nil, fmt.Errorf("allocating temp for sound output: %w", err)
		}
		defer release()
		in.Dst = tmpPath
	}

	result, err := f.Backend.SoundGeneration(ctx, in, opts...)
	if err != nil {
		return result, err
	}

	if frontendDst != "" && in.Dst != frontendDst {
		if err := f.retrieveOutputFile(ctx, in.Dst, frontendDst); err != nil {
			xlog.Warn("Failed to retrieve sound output", "error", err)
		}
	}

	return result, nil
}

func (f *FileStagingClient) SoundDetection(ctx context.Context, in *pb.SoundDetectionRequest, opts ...ggrpc.CallOption) (*pb.SoundDetectionResponse, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.SoundDetectionRequest)
	if in.Src != "" && isFilePath(in.Src) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Src, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging audio for sound detection: %w", err)
		}
		in.Src = backendPath
	}
	return f.Backend.SoundDetection(ctx, in, opts...)
}

// VAD stages an uploaded clip on the worker. The HTTP layer writes the file
// to a temp path on the frontend, and a remote backend cannot open that path.
// A request that carries samples in audio has nothing to copy.
func (f *FileStagingClient) VAD(ctx context.Context, in *pb.VADRequest, opts ...ggrpc.CallOption) (*pb.VADResponse, error) {
	if in.GetDst() == "" || !isFilePath(in.GetDst()) {
		return f.Backend.VAD(ctx, in, opts...)
	}
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.VADRequest)

	backendPath, err := f.stageInputFile(ctx, lifecycle, in.Dst, "inputs")
	if err != nil {
		return nil, fmt.Errorf("staging audio for VAD: %w", err)
	}
	in.Dst = backendPath
	// The file is the input. Drop any samples so the worker does not also
	// receive the array this request was not meant to carry.
	in.Audio = nil
	return f.Backend.VAD(ctx, in, opts...)
}

func (f *FileStagingClient) Diarize(ctx context.Context, in *pb.DiarizeRequest, opts ...ggrpc.CallOption) (*pb.DiarizeResponse, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.DiarizeRequest)

	// Stage input audio file
	if in.Dst != "" && isFilePath(in.Dst) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Dst, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging audio for diarization: %w", err)
		}
		in.Dst = backendPath
	}

	return f.Backend.Diarize(ctx, in, opts...)
}

// VoiceVerify stages both clips on the worker. The HTTP layer writes request
// audio to a temp file on the frontend, and a remote backend cannot open that
// path.
func (f *FileStagingClient) VoiceVerify(ctx context.Context, in *pb.VoiceVerifyRequest, opts ...ggrpc.CallOption) (*pb.VoiceVerifyResponse, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.VoiceVerifyRequest)

	if in.Audio1 != "" && isFilePath(in.Audio1) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Audio1, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging first audio for voice verify: %w", err)
		}
		in.Audio1 = backendPath
	}
	if in.Audio2 != "" && isFilePath(in.Audio2) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Audio2, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging second audio for voice verify: %w", err)
		}
		in.Audio2 = backendPath
	}

	return f.Backend.VoiceVerify(ctx, in, opts...)
}

// VoiceAnalyze stages the clip on the worker; see VoiceVerify.
func (f *FileStagingClient) VoiceAnalyze(ctx context.Context, in *pb.VoiceAnalyzeRequest, opts ...ggrpc.CallOption) (*pb.VoiceAnalyzeResponse, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.VoiceAnalyzeRequest)

	if in.Audio != "" && isFilePath(in.Audio) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Audio, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging audio for voice analyze: %w", err)
		}
		in.Audio = backendPath
	}

	return f.Backend.VoiceAnalyze(ctx, in, opts...)
}

// VoiceEmbed stages the clip on the worker; see VoiceVerify. Register and
// identify go through this call too.
func (f *FileStagingClient) VoiceEmbed(ctx context.Context, in *pb.VoiceEmbedRequest, opts ...ggrpc.CallOption) (*pb.VoiceEmbedResponse, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.VoiceEmbedRequest)

	if in.Audio != "" && isFilePath(in.Audio) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Audio, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging audio for voice embed: %w", err)
		}
		in.Audio = backendPath
	}

	return f.Backend.VoiceEmbed(ctx, in, opts...)
}

// AudioTransform stages the input and reference audio on the worker, runs the
// transform into a worker-side temp file and brings every output back to the
// frontend paths the caller asked for.
//
// A multi-output transform (source separation) writes one file per stem next
// to dst on the worker and reports their worker paths in the result. Each one
// is retrieved beside the frontend dst, named like the backend names
// siblings, and the result is rewritten to frontend paths. Any retrieval failure is
// an error: a caller that gets a result naming a missing file cannot tell it
// from a backend bug.
func (f *FileStagingClient) AudioTransform(ctx context.Context, in *pb.AudioTransformRequest, opts ...ggrpc.CallOption) (*pb.AudioTransformResult, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.AudioTransformRequest)

	if in.AudioPath != "" && isFilePath(in.AudioPath) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.AudioPath, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging audio for transform: %w", err)
		}
		in.AudioPath = backendPath
	}
	if in.ReferencePath != "" && isFilePath(in.ReferencePath) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.ReferencePath, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging reference audio for transform: %w", err)
		}
		in.ReferencePath = backendPath
	}

	frontendDst := in.Dst
	if frontendDst != "" {
		tmpPath, release, err := f.allocRemoteOutput(ctx)
		if err != nil {
			return nil, fmt.Errorf("allocating temp for transform output: %w", err)
		}
		defer release()
		in.Dst = tmpPath
	}

	result, err := f.Backend.AudioTransform(ctx, in, opts...)
	if err != nil || frontendDst == "" || in.Dst == frontendDst {
		return result, err
	}

	if err := f.retrieveOutputFile(ctx, in.Dst, frontendDst); err != nil {
		return nil, fmt.Errorf("retrieving transform output: %w", err)
	}
	if result == nil {
		return result, nil
	}
	result.Dst = frontendDst

	// The backend writes each stem beside its dst as "<stem of dst>.<name><ext>".
	// The worker dst is a temp name, so the frontend names are built the same
	// way from the frontend dst: that is where the caller looks for them.
	ext := filepath.Ext(frontendDst)
	localPrefix := strings.TrimSuffix(frontendDst, ext)
	if ext == "" {
		ext = ".wav"
	}
	// The stems are output files on the worker too.
	var remoteStems []string
	defer func() { f.releaseRemoteOutputs(remoteStems...) }()
	for _, stem := range result.Stems {
		if stem.Dst == "" {
			continue
		}
		remoteStems = append(remoteStems, stem.Dst)
		if stem.Name == "" {
			return nil, fmt.Errorf("transform stem %q has no name", stem.Dst)
		}
		localStem := localPrefix + "." + stem.Name + ext
		if err := f.retrieveOutputFile(ctx, stem.Dst, localStem); err != nil {
			return nil, fmt.Errorf("retrieving transform stem %q: %w", stem.Name, err)
		}
		stem.Dst = localStem
	}
	return result, nil
}

func (f *FileStagingClient) AudioTranscription(ctx context.Context, in *pb.TranscriptRequest, opts ...ggrpc.CallOption) (*pb.TranscriptResult, error) {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.TranscriptRequest)

	// Stage input audio file
	if in.Dst != "" && isFilePath(in.Dst) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Dst, "inputs")
		if err != nil {
			return nil, fmt.Errorf("staging audio for transcription: %w", err)
		}
		in.Dst = backendPath
	}

	return f.Backend.AudioTranscription(ctx, in, opts...)
}

func (f *FileStagingClient) AudioTranscriptionStream(ctx context.Context, in *pb.TranscriptRequest, fn func(chunk *pb.TranscriptStreamResponse), opts ...ggrpc.CallOption) error {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.TranscriptRequest)

	// Stage input audio file
	if in.Dst != "" && isFilePath(in.Dst) {
		backendPath, err := f.stageInputFile(ctx, lifecycle, in.Dst, "inputs")
		if err != nil {
			return fmt.Errorf("staging audio for transcription stream: %w", err)
		}
		in.Dst = backendPath
	}

	return f.Backend.AudioTranscriptionStream(ctx, in, fn, opts...)
}

func (f *FileStagingClient) ExportModel(ctx context.Context, in *pb.ExportModelRequest, opts ...ggrpc.CallOption) (*pb.Result, error) {
	frontendOutputPath := in.OutputPath
	if frontendOutputPath != "" {
		if err := os.MkdirAll(frontendOutputPath, 0750); err != nil {
			xlog.Warn("Failed to create export output directory", "path", frontendOutputPath, "error", err)
		}
	}

	result, err := f.Backend.ExportModel(ctx, in, opts...)
	if err != nil {
		return result, err
	}
	if !result.Success {
		return result, nil
	}

	// Fetch exported files from the worker back to the frontend
	if frontendOutputPath != "" {
		modelName := filepath.Base(frontendOutputPath)
		keyPrefix := storage.ModelKey(modelName) // "models/<modelName>"

		files, err := f.stager.ListRemoteDir(ctx, f.nodeID, keyPrefix)
		if err != nil {
			return &pb.Result{Success: false, Message: fmt.Sprintf("listing remote export dir: %v", err)}, nil
		}
		if len(files) == 0 {
			return &pb.Result{Success: false, Message: "export produced no files on worker"}, nil
		}

		for _, relPath := range files {
			key := keyPrefix + "/" + relPath
			localDst := filepath.Join(frontendOutputPath, relPath)
			if err := os.MkdirAll(filepath.Dir(localDst), 0750); err != nil {
				xlog.Warn("Failed to create directory for export file", "path", filepath.Dir(localDst), "error", err)
			}

			if err := f.stager.FetchRemoteByKey(ctx, f.nodeID, key, localDst); err != nil {
				return &pb.Result{Success: false, Message: fmt.Sprintf("fetching export file %s: %v", relPath, err)}, nil
			}
			xlog.Debug("Retrieved export file from worker", "file", relPath, "localDst", localDst)
		}
	}

	return result, nil
}

func (f *FileStagingClient) StartQuantization(ctx context.Context, in *pb.QuantizationRequest, opts ...ggrpc.CallOption) (*pb.QuantizationJobResult, error) {
	// Ensure the local output directory exists so the fetched file can be written
	if in.OutputDir != "" {
		if err := os.MkdirAll(in.OutputDir, 0750); err != nil {
			xlog.Warn("Failed to create quantization output directory", "path", in.OutputDir, "error", err)
		}
	}
	return f.Backend.StartQuantization(ctx, in, opts...)
}

func (f *FileStagingClient) QuantizationProgress(ctx context.Context, in *pb.QuantizationProgressRequest, fn func(update *pb.QuantizationProgressUpdate), opts ...ggrpc.CallOption) error {
	return f.Backend.QuantizationProgress(ctx, in, func(update *pb.QuantizationProgressUpdate) {
		// When quantization completes, fetch the output file from the worker.
		// Use a fresh context because quantization can take hours and the
		// original request context may have expired by the time this fires.
		if update.OutputFile != "" && update.Status == "completed" {
			relPath := strings.TrimPrefix(update.OutputFile, "/"+storage.DataKeyPrefix)
			key := storage.DataKey(relPath)
			fetchCtx, fetchCancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer fetchCancel()
			if err := f.stager.FetchRemoteByKey(fetchCtx, f.nodeID, key, update.OutputFile); err != nil {
				xlog.Warn("Failed to retrieve quantization output", "file", update.OutputFile, "error", err)
			}
		}
		fn(update)
	}, opts...)
}

// --- helpers ---

// stageMultimodalInputs stages Images, Videos, Audios fields in PredictOptions
// if they are file paths (not base64 or URLs).
func (f *FileStagingClient) stageMultimodalInputs(
	ctx context.Context,
	lifecycle *stagedInputLifecycle,
	in *pb.PredictOptions,
) (*pb.PredictOptions, error) {
	var err error
	in.Images, err = f.stagePathSlice(ctx, lifecycle, in.Images, "inputs")
	if err != nil {
		return nil, fmt.Errorf("staging predict images: %w", err)
	}
	in.Videos, err = f.stagePathSlice(ctx, lifecycle, in.Videos, "inputs")
	if err != nil {
		return nil, fmt.Errorf("staging predict videos: %w", err)
	}
	in.Audios, err = f.stagePathSlice(ctx, lifecycle, in.Audios, "inputs")
	if err != nil {
		return nil, fmt.Errorf("staging predict audios: %w", err)
	}
	return in, nil
}

func (f *FileStagingClient) stagePathSlice(
	ctx context.Context,
	lifecycle *stagedInputLifecycle,
	paths []string,
	category string,
) ([]string, error) {
	result := make([]string, len(paths))
	for i, p := range paths {
		if isFilePath(p) {
			backendPath, err := f.stageInputFile(ctx, lifecycle, p, category)
			if err != nil {
				return nil, fmt.Errorf("staging input %d: %w", i, err)
			}
			result[i] = backendPath
		} else {
			result[i] = p
		}
	}
	return result, nil
}

// maxPathLength is PATH_MAX on Linux, the longest of the supported systems.
const maxPathLength = 4096

// isFilePath checks if a string looks like a local file path (not base64 or URL).
func isFilePath(s string) bool {
	if s == "" {
		return false
	}
	// Base64 data URIs
	if strings.HasPrefix(s, "data:") {
		return false
	}
	// URLs
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return false
	}
	// Raw JPEG base64 begins with /9j because every JPEG starts with the
	// FF D8 FF marker. Do not mistake that leading slash for an absolute path.
	if isRawJPEGBase64(s) {
		return false
	}
	// The slash is part of the base64 alphabet: a longer text is inline data.
	if len(s) >= maxPathLength {
		return false
	}
	// Starts with / (absolute path) or contains path separator
	return s[0] == '/' || filepath.IsAbs(s)
}

func isRawJPEGBase64(s string) bool {
	if len(s) < 4 {
		return false
	}
	prefix, err := base64.StdEncoding.DecodeString(s[:4])
	if err != nil || len(prefix) != 3 || prefix[0] != 0xff || prefix[1] != 0xd8 || prefix[2] != 0xff {
		return false
	}
	_, err = io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(s)))
	return err == nil
}

// copyFile copies src to dst.
func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0750); err != nil {
		return err
	}
	in, err := os.Open(src) // #nosec G304 -- src is a path the staging client built itself from a model or output directory, never a request value
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst) // #nosec G304 -- dst is a path the staging client built itself from a model or output directory, never a request value
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func (f *FileStagingClient) TTSLive(ctx context.Context, in *pb.TTSRequest, text <-chan string, fn func([]byte) error) error {
	lifecycle := f.newStagedInputLifecycle()
	defer lifecycle.release()
	in = proto.Clone(in).(*pb.TTSRequest)

	// Model path and voice are handled as in TTS above.
	if in.Model != "" && isFilePath(in.Model) {
		in.Model = f.translateModelPath(in.Model)
	}
	if in.Voice != "" && isFilePath(in.Voice) {
		backendPath, err := f.uploadInputFile(ctx, lifecycle, in.Voice, "inputs")
		if err != nil {
			return fmt.Errorf("staging streaming TTS voice reference: %w", err)
		}
		in.Voice = backendPath
	}
	if err := f.stageTTSReferences(ctx, lifecycle, in); err != nil {
		return err
	}

	live, ok := f.Backend.(grpc.TTSLiveBackend)
	if !ok {
		return fmt.Errorf("backend does not support incremental text TTS")
	}
	return live.TTSLive(ctx, in, text, fn)
}
