package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

const (
	groqCompletionsURL   = "https://api.groq.com/openai/v1/chat/completions"
	geminiCompletionsURL = "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"
	cloudflareRunURLFmt  = "https://api.cloudflare.com/client/v4/accounts/%s/ai/run/%s"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type ResponseFormatArgs struct {
	ReplyText       string `json:"reply_text"`
	ReactionEmoji   string `json:"reaction_emoji"`
	StickerCategory string `json:"sticker_category"`
	SendVoiceNote   string `json:"send_voice_note"`
}

type GroqClient struct {
	apiKey      string
	model       string
	visionModel string
	httpClient  *http.Client
	geminiKey   string
	geminiModel string

	cfAccountID string
	cfAPIToken  string
	cfModel     string
}

// SetGeminiFallback is used for text replies when Groq fails or hits its limit.
func (g *GroqClient) SetGeminiFallback(key, model string) {
	g.geminiKey = key
	g.geminiModel = model
}

// SetCloudflareFallback is the 3rd-line fallback, tried only when both Groq
// and Gemini fail. Uses Cloudflare Workers AI's REST API (not Anthropic's
// Claude API, despite the model name containing "ai" providers — this is
// Cloudflare's own hosted-model product).
func (g *GroqClient) SetCloudflareFallback(accountID, apiToken, model string) {
	g.cfAccountID = accountID
	g.cfAPIToken = apiToken
	g.cfModel = model
}

func (g *GroqClient) cloudflareReply(ctx context.Context, messages []Message) (string, error) {
	msgs := append([]Message{}, messages...)
	msgs[0].Content += "\n\nNo tools are available now. Answer with only the short reply text."

	body, err := json.Marshal(map[string]interface{}{"messages": msgs})
	if err != nil {
		return "", err
	}

	url := fmt.Sprintf(cloudflareRunURLFmt, g.cfAccountID, g.cfModel)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.cfAPIToken)

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("cloudflare workers AI error (%d): %s", resp.StatusCode, string(respBytes))
	}

	// Cloudflare Workers AI's response shape differs from the OpenAI-style
	// ones above: {"result": {"response": "..."}, "success": true, ...}.
	// Some chat models instead nest OpenAI-style choices under result, so we
	// try both shapes before giving up.
	var out struct {
		Success bool `json:"success"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Result struct {
			Response string `json:"response"`
			Choices  []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		} `json:"result"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return "", err
	}
	if !out.Success {
		if len(out.Errors) > 0 {
			return "", fmt.Errorf("cloudflare workers AI error: %s", out.Errors[0].Message)
		}
		return "", fmt.Errorf("cloudflare workers AI returned success=false")
	}
	if out.Result.Response != "" {
		return out.Result.Response, nil
	}
	if len(out.Result.Choices) > 0 {
		return out.Result.Choices[0].Message.Content, nil
	}
	return "", fmt.Errorf("no response text returned by cloudflare workers AI")
}

func (g *GroqClient) geminiReply(ctx context.Context, messages []Message) (string, error) {
	msgs := append([]Message{}, messages...)
	msgs[0].Content += "\n\nNo tools are available now. Answer with only the short reply text."

	body, err := json.Marshal(map[string]interface{}{"model": g.geminiModel, "messages": msgs})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", geminiCompletionsURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.geminiKey)

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("gemini API error (%d): %s", resp.StatusCode, string(respBytes))
	}

	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("no choices returned by gemini")
	}
	return out.Choices[0].Message.Content, nil
}

func NewGroqClient(apiKey, model, visionModel string) *GroqClient {
	return &GroqClient{
		apiKey:      apiKey,
		model:       model,
		visionModel: visionModel,
		httpClient:  &http.Client{Timeout: 30 * time.Second},
	}
}

// doWithRetry posts the request body to Groq, retrying once or twice on a 429
// rate-limit response. Groq's 429 body/headers say how long to wait; without
// this, a single rate-limited moment (common on the free/on_demand tier) used
// to surface immediately to the user as a broken, off-topic "mood off" reply.
func (g *GroqClient) doWithRetry(ctx context.Context, bodyBytes []byte) ([]byte, int, error) {
	const maxAttempts = 3
	var lastBody []byte
	var lastStatus int

	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", groqCompletionsURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, 0, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+g.apiKey)

		resp, err := g.httpClient.Do(req)
		if err != nil {
			return nil, 0, fmt.Errorf("execute request: %w", err)
		}
		respBytes, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return nil, 0, fmt.Errorf("read response body: %w", readErr)
		}

		lastBody, lastStatus = respBytes, resp.StatusCode

		if resp.StatusCode != http.StatusTooManyRequests {
			return respBytes, resp.StatusCode, nil
		}

		if attempt == maxAttempts-1 {
			break
		}

		wait := retryWait(resp.Header.Get("Retry-After"), attempt)
		select {
		case <-ctx.Done():
			return lastBody, lastStatus, nil
		case <-time.After(wait):
		}
	}

	return lastBody, lastStatus, nil
}

// retryWait figures out how long to back off before retrying a 429. It
// prefers the server's own Retry-After header (Groq sends one), falling back
// to a short exponential backoff, and never waits more than 5s so a rate
// limit still fails fast rather than leaving the user hanging mid-chat.
func retryWait(retryAfter string, attempt int) time.Duration {
	if retryAfter != "" {
		if secs, err := time.ParseDuration(retryAfter + "s"); err == nil && secs > 0 {
			if secs > 5*time.Second {
				return 5 * time.Second
			}
			return secs
		}
	}
	wait := time.Duration(800*(attempt+1)) * time.Millisecond
	if wait > 5*time.Second {
		wait = 5 * time.Second
	}
	return wait
}

func (g *GroqClient) GenerateResponse(ctx context.Context, systemPrompt string, history []Message) (*ResponseFormatArgs, error) {
	messages := make([]Message, 0, len(history)+1)
	messages = append(messages, Message{Role: "system", Content: systemPrompt})
	messages = append(messages, history...)

	toolSchema := map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "format_response",
			"description": "Formats Kavya's response text, reaction emoji, and sticker category.",
			"parameters": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"reply_text": map[string]interface{}{
						"type":        "string",
						"description": "Short 1-line conversational text, 2-14 words. Always required, never empty or 'no_output'.",
					},
					"reaction_emoji": map[string]interface{}{
						"type":        "string",
						"description": "Choose from [❤️, 🥰, 😍, 🤣, 😂, 😭, 🥹, 🔥, ✨, 👀, 👍, 👏, 🙏, 👌, 💯, 💔, 🤔, 🤨, 😐, 💅, 🕊, 👻, 🗿, 🥀, 🎀, 🙂, 🔪, 🙄, 😋, 😗, 🖐, 🥲, 🤡, 😒] or 'no_reaction'.",
					},
					"sticker_category": map[string]interface{}{
						"type":        "string",
						"description": "One of [love, laughing, sassy, cool, blushing, neutral, angry, thinking, confused, crying, sad, celebrate, shocked, agreement, greeting, dismiss, playful, secret, sleepy, no_sticker]. Always select 'no_sticker'.",
					},
					"send_voice_note": map[string]interface{}{
						"type":        "string",
						"description": "Always 'no_voice'.",
					},
				},
				"required": []string{"reply_text", "reaction_emoji", "sticker_category", "send_voice_note"},
			},
		},
	}

	payload := map[string]interface{}{
		"model":       g.model,
		"messages":    messages,
		"tools":       []interface{}{toolSchema},
		"tool_choice": map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": "format_response"}},
		"temperature": 0.65,
		// Replies are 2-14 words plus a few short tool fields, so 160 tokens is
		// plenty of headroom. Keeping this small matters: Groq's free/on_demand
		// tier rate-limits on tokens-per-minute (OTPM), and the "requested"
		// tokens counted against that limit scale with max_tokens, not just
		// what's actually used. A smaller budget here means fewer 429s.
		"max_tokens": 160,
		"top_p":      1.0,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	respBytes, status, err := g.doWithRetry(ctx, bodyBytes)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("groq API error (%d): %s", status, string(respBytes))
	}
	if err != nil {
		if g.geminiKey != "" {
			log.Printf("Groq failed, trying Gemini: %v", err)
			text, gemErr := g.geminiReply(ctx, messages)
			if gemErr == nil {
				return &ResponseFormatArgs{
					ReplyText:       SanitizeText(text),
					ReactionEmoji:   "no_reaction",
					StickerCategory: "no_sticker",
					SendVoiceNote:   "no_voice",
				}, nil
			}
			err = fmt.Errorf("%v; gemini fallback: %w", err, gemErr)
		}

		if g.cfAccountID == "" || g.cfAPIToken == "" {
			return nil, err
		}
		log.Printf("Gemini also failed, trying Cloudflare Workers AI: %v", err)
		text, cfErr := g.cloudflareReply(ctx, messages)
		if cfErr != nil {
			return nil, fmt.Errorf("%v; cloudflare fallback: %w", err, cfErr)
		}
		return &ResponseFormatArgs{
			ReplyText:       SanitizeText(text),
			ReactionEmoji:   "no_reaction",
			StickerCategory: "no_sticker",
			SendVoiceNote:   "no_voice",
		}, nil
	}

	var groqResp struct {
		Choices []struct {
			Message struct {
				Role      string     `json:"role"`
				Content   string     `json:"content"`
				ToolCalls []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}

	if err := json.Unmarshal(respBytes, &groqResp); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}

	if len(groqResp.Choices) == 0 {
		return nil, fmt.Errorf("no choices returned by groq")
	}

	choice := groqResp.Choices[0].Message
	result := &ResponseFormatArgs{
		ReactionEmoji:   "no_reaction",
		StickerCategory: "no_sticker",
		SendVoiceNote:   "no_voice",
	}

	if len(choice.ToolCalls) > 0 {
		argsStr := choice.ToolCalls[0].Function.Arguments
		if err := json.Unmarshal([]byte(argsStr), result); err != nil {
			result.ReplyText = SanitizeText(choice.Content)
		} else {
			result.ReplyText = SanitizeText(result.ReplyText)
		}
	} else {
		result.ReplyText = SanitizeText(choice.Content)
	}

	return result, nil
}

func (g *GroqClient) DescribeImage(ctx context.Context, imageData []byte) (string, error) {
	b64Image := base64.StdEncoding.EncodeToString(imageData)
	dataURL := fmt.Sprintf("data:image/jpeg;base64,%s", b64Image)

	messages := []map[string]interface{}{
		{
			"role": "user",
			"content": []map[string]interface{}{
				{
					"type": "text",
					"text": "Describe what is visible in this image in 1 brief, natural sentence like a human friend glancing at it.",
				},
				{
					"type": "image_url",
					"image_url": map[string]string{
						"url": dataURL,
					},
				},
			},
		},
	}

	payload := map[string]interface{}{
		"model":       g.visionModel,
		"messages":    messages,
		"temperature": 0.5,
		"max_tokens":  150,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", groqCompletionsURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.apiKey)

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	var groqResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}

	if err := json.Unmarshal(respBytes, &groqResp); err != nil {
		return "", err
	}

	if len(groqResp.Choices) == 0 {
		return "", fmt.Errorf("no vision choices returned")
	}

	return groqResp.Choices[0].Message.Content, nil
}
