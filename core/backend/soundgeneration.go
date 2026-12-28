package backend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/trace"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/utils"
)

func SoundGeneration(
	ctx context.Context,
	text string,
	duration *float32,
	temperature *float32,
	doSample *bool,
	sourceFile *string,
	sourceDivisor *int32,
	think *bool,
	caption string,
	lyrics string,
	bpm *int32,
	keyscale string,
	language string,
	timesignature string,
	instrumental *bool,
	params map[string]string,
	loader *model.ModelLoader,
	appConfig *config.ApplicationConfig,
	modelConfig config.ModelConfig,
	expanded ...bool,
) (string, *proto.Result, error) {

	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	opts := ModelOptions(modelConfig, appConfig, model.WithContext(ctx))
	soundGenModel, err := loader.Load(opts...)
	if err != nil {
		recordModelLoadFailure(appConfig, modelConfig.Name, modelConfig.Backend, err, nil)
		return "", nil, err
	}

	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if soundGenModel == nil {
		return "", nil, fmt.Errorf("could not load sound generation model")
	}

	if err := os.MkdirAll(appConfig.GeneratedContentDir, 0750); err != nil {
		return "", nil, fmt.Errorf("failed creating audio directory: %s", err)
	}

	audioDir := filepath.Join(appConfig.GeneratedContentDir, "audio")
	if err := os.MkdirAll(audioDir, 0750); err != nil {
		return "", nil, fmt.Errorf("failed creating audio directory: %s", err)
	}

	// Format normalization can rename .wav to .flac, so existence of the
	// .wav path cannot determine whether an earlier recording owns this stem.
	fileName := utils.GenerateUniqueFileName(audioDir, "sound_generation_"+uuid.NewString(), ".wav")
	filePath := filepath.Join(audioDir, fileName)
	if filePath, err = filepath.Abs(filePath); err != nil {
		return "", nil, fmt.Errorf("failed resolving sound generation path: %w", err)
	}

	req := &proto.SoundGenerationRequest{
		Text: text,
		// Model is rewritten to a worker-local path by the distributed file
		// stager; ModelIdentity carries the untranslated value the backend
		// compares against what it loaded (#10952). They start out equal here
		// and must stay two separate fields.
		ModelIdentity: modelConfig.Model,
		Model:         modelConfig.Model,
		Dst:           filePath,
		Sample:        doSample,
		Duration:      duration,
		Temperature:   temperature,
		Src:           sourceFile,
		SrcDivisor:    sourceDivisor,
		Params:        params,
	}
	if len(expanded) > 0 && expanded[0] {
		req.Expanded = &expanded[0]
		req.Text = ""
		req.Caption = &caption
		req.Lyrics = &lyrics
	}
	if think != nil {
		req.Think = think
	}
	if caption != "" {
		req.Caption = &caption
	}
	if lyrics != "" {
		req.Lyrics = &lyrics
	}
	if bpm != nil {
		req.Bpm = bpm
	}
	if keyscale != "" {
		req.Keyscale = &keyscale
	}
	if language != "" {
		req.Language = &language
	}
	if timesignature != "" {
		req.Timesignature = &timesignature
	}
	if instrumental != nil {
		req.Instrumental = instrumental
	}

	release, err := AcquireGlobalBackendSlot()
	if err != nil {
		return "", nil, err
	}
	defer release()
	var startTime time.Time
	var traceID string
	if appConfig.EnableTracing {
		trace.InitBackendTracingIfEnabled(appConfig.TracingMaxItems, appConfig.TracingMaxBodyBytes)
		startTime = time.Now()
		summary := trace.TruncateString(text, 200)
		if summary == "" && caption != "" {
			summary = trace.TruncateString(caption, 200)
		}
		traceID = trace.BeginBackendTraceFor(ctx, trace.BackendTrace{Timestamp: startTime, Type: trace.BackendTraceSoundGeneration, ModelName: modelConfig.Name, Backend: modelConfig.Backend, Summary: summary})
	}
	defer trace.CancelBackendTrace(traceID)

	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	defer hideOutputFor(ctx, loader, modelConfig)()
	res, err := soundGenModel.SoundGeneration(ctx, req)

	if appConfig.EnableTracing {
		errStr := ""
		if err != nil {
			errStr = err.Error()
		} else if res != nil && !res.Success {
			errStr = fmt.Sprintf("sound generation error: %s", res.Message)
		}

		summary := trace.TruncateString(text, 200)
		if summary == "" && caption != "" {
			summary = trace.TruncateString(caption, 200)
		}

		traceData := map[string]any{
			"text":    text,
			"caption": caption,
			"lyrics":  lyrics,
		}
		if duration != nil {
			traceData["duration"] = *duration
		}
		if temperature != nil {
			traceData["temperature"] = *temperature
		}

		trace.RecordBackendTraceFor(ctx, trace.BackendTrace{
			ID:        traceID,
			Timestamp: startTime,
			Duration:  time.Since(startTime),
			Type:      trace.BackendTraceSoundGeneration,
			ModelName: modelConfig.Name,
			Backend:   modelConfig.Backend,
			Summary:   summary,
			Error:     errStr,
			Data:      traceData,
		})
	}

	if err != nil {
		return "", nil, err
	}
	if res != nil && !res.Success {
		return "", nil, fmt.Errorf("error during sound generation: %s", res.Message)
	}
	return filePath, res, nil
}
