package schema

import (
	"encoding/json"
	"time"
)

type TranscriptionSegment struct {
	Id      int                 `json:"id"`
	Start   time.Duration       `json:"start"`
	End     time.Duration       `json:"end"`
	Text    string              `json:"text"`
	Tokens  []int               `json:"tokens"`
	Speaker string              `json:"speaker,omitempty"`
	Words   []TranscriptionWord `json:"words,omitempty"`
}

type TranscriptionWord struct {
	Start   time.Duration `json:"start"`
	End     time.Duration `json:"end"`
	Text    string        `json:"text"`
	Speaker string        `json:"speaker,omitempty"`
	// Confidence is the recognizer's confidence in (0,1]. Zero means the
	// backend does not report one, so the field is left out of the JSON.
	Confidence float32 `json:"confidence,omitempty"`
}

type TranscriptionResult struct {
	Segments []TranscriptionSegment `json:"segments,omitempty"`
	Words    []TranscriptionWord    `json:"words,omitempty"`
	Text     string                 `json:"text"`
	Language string                 `json:"language,omitempty"`
	Duration float64                `json:"duration,omitempty"`
	// Eou reports that the decode ended on the model's end-of-utterance
	// special token (emitted by streaming-EOU models such as
	// parakeet_realtime_eou_120m-v1; always false elsewhere). The marker
	// itself never appears in Text.
	Eou bool `json:"eou,omitempty"`
}

type TranscriptionSegmentSeconds struct {
	Id      int                        `json:"id"`
	Start   float64                    `json:"start"`
	End     float64                    `json:"end"`
	Text    string                     `json:"text"`
	Tokens  []int                      `json:"tokens"`
	Speaker string                     `json:"speaker,omitempty"`
	Words   []TranscriptionWordSeconds `json:"words,omitempty"`
}

type TranscriptionWordSeconds struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Text    string  `json:"text"`
	Speaker string  `json:"speaker,omitempty"`
	// Confidence: see TranscriptionWord.
	Confidence float32 `json:"confidence,omitempty"`
}

// MarshalJSON also writes the word under "word", the key OpenAI uses for
// verbose_json words and the one its SDKs read. "text" stays for existing
// clients.
func (w TranscriptionWordSeconds) MarshalJSON() ([]byte, error) {
	type plain TranscriptionWordSeconds
	return json.Marshal(struct {
		plain
		Word string `json:"word"`
	}{plain(w), w.Text})
}

type TranscriptionResultSeconds struct {
	Segments []TranscriptionSegmentSeconds `json:"segments,omitempty"`
	Words    []TranscriptionWordSeconds    `json:"words,omitempty"`
	Text     string                        `json:"text"`
	Language string                        `json:"language,omitempty"`
	Duration float64                       `json:"duration,omitempty"`
}
