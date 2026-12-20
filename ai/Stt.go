package ai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// TranscribeAudio sends a voice note's raw audio bytes to Groq's Whisper
// transcription endpoint and returns the recognized text. filename just
// needs a plausible audio extension (Telegram voice notes are .ogg).
func TranscribeAudio(apiKey string, audioBytes []byte, filename string) (string, error) {
	apiKey = strings.TrimSpace(strings.Split(apiKey, ",")[0])
	if apiKey == "" {
		return "", fmt.Errorf("no groq api key configured for transcription")
	}
	if filename == "" {
		filename = "voice.ogg"
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(audioBytes); err != nil {
		return "", err
	}
	_ = writer.WriteField("model", "whisper-large-v3-turbo")
	_ = writer.WriteField("response_format", "json")
	if err := writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequest("POST", "https://api.groq.com/openai/v1/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	client := &http.Client{Timeout: 25 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("groq transcription error (%d): %s", resp.StatusCode, string(respBytes))
	}

	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Text), nil
}
