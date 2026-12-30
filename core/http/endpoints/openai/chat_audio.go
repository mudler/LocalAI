package openai

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/audio"
)

const (
	// AudioFormatWAV is a RIFF/WAVE file around the PCM. It is the default of
	// a non-streaming request.
	AudioFormatWAV = "wav"
	// AudioFormatPCM16 is raw signed 16-bit little-endian mono PCM. It is the
	// only format of a streaming request: a stream is a series of slices of
	// one clip and a header per slice would not play.
	AudioFormatPCM16 = "pcm16"

	// defaultAudioSampleRate applies when the backend does not report the
	// rate of its audio. It is the rate of OpenAI's audio output.
	defaultAudioSampleRate = 24000

	// audioExpiry is how long the audio id stays valid in OpenAI. LocalAI
	// keeps no audio state, so it only reports the time.
	audioExpiry = time.Hour
)

// Metadata keys the backend reads to know that spoken output was asked for.
const (
	metadataOutputModalities = "output_modalities"
	metadataAudioVoice       = "audio_voice"
)

// resolveAudioOutput reads the modalities and audio fields of a chat
// request. It returns nil when the caller did not ask for audio, so a request
// without modalities, or with text only, runs the unchanged text path.
// A request for audio the model cannot produce, or with a format that is not
// supported, gets a 400.
func resolveAudioOutput(input *schema.OpenAIRequest, cfg *config.ModelConfig, stream bool) (*schema.AudioOutputState, error) {
	wantsAudio := false
	for _, m := range input.Modalities {
		switch strings.ToLower(m) {
		case config.ModalityText:
		case config.ModalityAudio:
			wantsAudio = true
		default:
			return nil, echo.NewHTTPError(http.StatusBadRequest,
				fmt.Sprintf("invalid value %q in 'modalities': supported values are \"text\" and \"audio\"", m))
		}
	}
	if !wantsAudio {
		if input.Audio != nil && len(input.Modalities) > 0 {
			return nil, echo.NewHTTPError(http.StatusBadRequest,
				"'audio' options need \"audio\" in 'modalities'")
		}
		return nil, nil
	}

	if !slices.Contains(cfg.KnownOutputModalities, config.ModalityAudio) {
		return nil, echo.NewHTTPError(http.StatusBadRequest,
			fmt.Sprintf("model %q does not support audio output: it does not declare \"audio\" in known_output_modalities", input.Model))
	}

	format := ""
	voice := ""
	if input.Audio != nil {
		format = strings.ToLower(input.Audio.Format)
		voice = input.Audio.Voice
	}
	switch format {
	case "":
		if stream {
			format = AudioFormatPCM16
		} else {
			format = AudioFormatWAV
		}
	case AudioFormatWAV, AudioFormatPCM16:
	default:
		return nil, echo.NewHTTPError(http.StatusBadRequest,
			fmt.Sprintf("unsupported audio format %q: supported formats are %q and %q", input.Audio.Format, AudioFormatWAV, AudioFormatPCM16))
	}
	if stream && format != AudioFormatPCM16 {
		return nil, echo.NewHTTPError(http.StatusBadRequest,
			"streaming audio output only supports the \"pcm16\" format")
	}
	return &schema.AudioOutputState{Voice: voice, Format: format}, nil
}

// applyAudioOutputHints tells the backend that audio is wanted, and which
// voice. Backends that do not know the keys ignore them.
func applyAudioOutputHints(input *schema.OpenAIRequest, out *schema.AudioOutputState) {
	meta := make(map[string]string, len(input.Metadata)+2)
	for k, v := range input.Metadata {
		meta[k] = v
	}
	meta[metadataOutputModalities] = "text,audio"
	if out.Voice != "" {
		meta[metadataAudioVoice] = out.Voice
	}
	input.Metadata = meta
}

func clipRate(rate int) int {
	if rate <= 0 {
		return defaultAudioSampleRate
	}
	return rate
}

// encodeAudio returns the audio of a clip in the format asked for.
func encodeAudio(clip schema.AudioClip, format string) []byte {
	if format != AudioFormatWAV {
		return clip.PCM
	}
	var buf bytes.Buffer
	h := audio.NewWAVHeaderWithRate(uint32(len(clip.PCM)), uint32(clipRate(clip.SampleRate)))
	_ = h.Write(&buf)
	buf.Write(clip.PCM)
	return buf.Bytes()
}

// attachAudio adds the audio of each completion to its choice. The text stays
// in content as well as in the transcript, so a client that reads only text
// keeps working. Choices built for tool calls carry no audio.
func attachAudio(out *schema.AudioOutputState, id string, choices []schema.Choice, now time.Time) {
	if out == nil {
		return
	}
	for i := range choices {
		clip, ok := out.Clip(i)
		msg := choices[i].Message
		if !ok || msg == nil || len(msg.ToolCalls) > 0 {
			continue
		}
		msg.Audio = &schema.MessageAudio{
			ID:         fmt.Sprintf("audio_%s_%d", id, i),
			Data:       base64.StdEncoding.EncodeToString(encodeAudio(clip, out.Format)),
			Transcript: messageContentText(msg),
			ExpiresAt:  now.Add(audioExpiry).Unix(),
			SampleRate: clipRate(clip.SampleRate),
		}
	}
}

func messageContentText(m *schema.Message) string {
	switch v := m.Content.(type) {
	case string:
		return v
	case *string:
		if v != nil {
			return *v
		}
	}
	return ""
}

// audioDeltaChunk builds the SSE chunk for one slice of streamed audio. The
// transcript is the text that arrived with the slice.
func audioDeltaChunk(id, audioID, model string, created int, pcm []byte, sampleRate int, transcript string) schema.OpenAIResponse {
	return schema.OpenAIResponse{
		ID:      id,
		Created: created,
		Model:   model,
		Choices: []schema.Choice{{
			Index: 0,
			Delta: &schema.Message{Audio: &schema.MessageAudio{
				ID:         audioID,
				Data:       base64.StdEncoding.EncodeToString(pcm),
				Transcript: transcript,
				SampleRate: clipRate(sampleRate),
			}},
		}},
		Object: "chat.completion.chunk",
	}
}

// audioStreamID is the id every audio delta of one stream carries.
func audioStreamID(id string) string { return "audio_" + id }
