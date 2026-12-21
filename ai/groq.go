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
	"strings"
	"sync/atomic"
	"time"
)

const (
	groqCompletionsURL   = "https://api.groq.com/openai/v1/chat/completions"
	geminiCompletionsURL = "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"
	anthropicMessagesURL = "https://api.anthropic.com/v1/messages"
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
	groqKeys    []string
	groqIdx     atomic.Uint64
	model       string
	visionModel string
	httpClient  *http.Client

	geminiKeys  []string
	geminiIdx   atomic.Uint64
	geminiModel string

	anthropicKeys  []string
	anthropicIdx   atomic.Uint64
	anthropicModel string

	cfAccountID string
	cfAPIToken  string
	cfModel     string
}

func parseKeys(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		k := strings.TrimSpace(p)
		if k != "" {
			out = append(out, k)
		}
	}
	return out
}

func nextKey(keys []string, counter *atomic.Uint64) string {
	if len(keys) == 0 {
		return ""
	}
	idx := counter.Add(1) - 1
	return keys[idx%uint64(len(keys))]
}

func NewGroqClient(apiKey, model, visionModel string) *GroqClient {
	return &GroqClient{
		groqKeys:    parseKeys(apiKey),
		model:       model,
		visionModel: visionModel,
		httpClient:  &http.Client{Timeout: 18 * time.Second},
	}
}

func (g *GroqClient) SetGeminiFallback(key, model string) {
	g.geminiKeys = parseKeys(key)
	g.geminiModel = model
}

func (g *GroqClient) SetAnthropicFallback(key, model string) {
	g.anthropicKeys = parseKeys(key)
	g.anthropicModel = model
}

func (g *GroqClient) SetCloudflareFallback(accountID, apiToken, model string) {
	g.cfAccountID = accountID
	g.cfAPIToken = apiToken
	if strings.TrimSpace(model) == "" || strings.Contains(model, "deepseek-v4.1-flash-1017") {
		model = "@cf/meta/llama-3.1-8b-instruct"
	}
	g.cfModel = model
}

func (g *GroqClient) geminiReply(ctx context.Context, messages []Message) (string, error) {
	key := nextKey(g.geminiKeys, &g.geminiIdx)
	if key == "" {
		return "", fmt.Errorf("no gemini API key configured")
	}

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
	req.Header.Set("Authorization", "Bearer "+key)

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

func (g *GroqClient) anthropicReply(ctx context.Context, messages []Message) (string, error) {
	key := nextKey(g.anthropicKeys, &g.anthropicIdx)
	if key == "" {
		return "", fmt.Errorf("no anthropic API key configured")
	}

	var systemText string
	chatMsgs := make([]map[string]string, 0, len(messages))
	for _, m := range messages {
		if m.Role == "system" {
			if systemText != "" {
				systemText += "\n\n"
			}
			systemText += m.Content
			continue
		}
		role := m.Role
		if role != "user" && role != "assistant" {
			role = "user"
		}
		chatMsgs = append(chatMsgs, map[string]string{
			"role":    role,
			"content": m.Content,
		})
	}
	if systemText != "" {
		systemText += "\n\nNo tools are available now. Answer with only the short reply text."
	}

	payload := map[string]interface{}{
		"model":      g.anthropicModel,
		"max_tokens": 160,
		"system":     systemText,
		"messages":   chatMsgs,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", anthropicMessagesURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")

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
		return "", fmt.Errorf("anthropic API error (%d): %s", resp.StatusCode, string(respBytes))
	}

	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return "", err
	}
	for _, block := range out.Content {
		if block.Type == "text" && block.Text != "" {
			return block.Text, nil
		}
	}
	return "", fmt.Errorf("no text content returned by anthropic")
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

func (g *GroqClient) doWithRetry(ctx context.Context, bodyBytes []byte) ([]byte, int, error) {
	const maxAttempts = 2
	var lastBody []byte
	var lastStatus int

	for attempt := 0; attempt < maxAttempts; attempt++ {
		apiKey := nextKey(g.groqKeys, &g.groqIdx)
		if apiKey == "" {
			return nil, 0, fmt.Errorf("no groq API key configured")
		}

		req, err := http.NewRequestWithContext(ctx, "POST", groqCompletionsURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, 0, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)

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

func retryWait(retryAfter string, attempt int) time.Duration {
	if retryAfter != "" {
		if secs, err := time.ParseDuration(retryAfter + "s"); err == nil && secs > 0 {
			if secs > 2500*time.Millisecond {
				return 2500 * time.Millisecond
			}
			return secs
		}
	}
	wait := time.Duration(500*(attempt+1)) * time.Millisecond
	if wait > 2500*time.Millisecond {
		wait = 2500 * time.Millisecond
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
		"max_tokens":  160,
		"top_p":       1.0,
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
		if len(g.geminiKeys) > 0 {
			log.Printf("Groq failed, trying Gemini: %v", err)
			text, gemErr := g.geminiReply(ctx, messages)
			if gemErr == nil {
				return &ResponseFormatArgs{
					ReplyText:       SanitizeText(CleanModelText(text)),
					ReactionEmoji:   "no_reaction",
					StickerCategory: "no_sticker",
					SendVoiceNote:   "no_voice",
				}, nil
			}
			err = fmt.Errorf("%v; gemini fallback: %w", err, gemErr)
		}

		if len(g.anthropicKeys) > 0 {
			log.Printf("Trying Anthropic Claude fallback: %v", err)
			text, claudeErr := g.anthropicReply(ctx, messages)
			if claudeErr == nil {
				return &ResponseFormatArgs{
					ReplyText:       SanitizeText(CleanModelText(text)),
					ReactionEmoji:   "no_reaction",
					StickerCategory: "no_sticker",
					SendVoiceNote:   "no_voice",
				}, nil
			}
			err = fmt.Errorf("%v; anthropic fallback: %w", err, claudeErr)
		}

		if g.cfAccountID == "" || g.cfAPIToken == "" {
			return nil, err
		}
		log.Printf("Trying Cloudflare Workers AI fallback: %v", err)
		text, cfErr := g.cloudflareReply(ctx, messages)
		if cfErr != nil {
			return nil, fmt.Errorf("%v; cloudflare fallback: %w", err, cfErr)
		}
		return &ResponseFormatArgs{
			ReplyText:       SanitizeText(CleanModelText(text)),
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
			result.ReplyText = SanitizeText(CleanModelText(choice.Content))
		} else {
			result.ReplyText = SanitizeText(result.ReplyText)
		}
	} else {
		result.ReplyText = SanitizeText(CleanModelText(choice.Content))
	}

	return result, nil
}

func (g *GroqClient) DescribeImage(ctx context.Context, imageData []byte) (string, error) {
	b64Image := base64.StdEncoding.EncodeToString(imageData)
	dataURL := fmt.Sprintf("data:image/jpeg;base64,%s", b64Image)
	promptText := "Describe what is visible in this image in 1 brief, natural sentence like a human friend glancing at it."

	if len(g.groqKeys) > 0 {
		visionKey := nextKey(g.groqKeys, &g.groqIdx)
		payload := map[string]interface{}{
			"model": g.visionModel,
			"messages": []map[string]interface{}{
				{
					"role": "user",
					"content": []map[string]interface{}{
						{"type": "text", "text": promptText},
						{"type": "image_url", "image_url": map[string]string{"url": dataURL}},
					},
				},
			},
			"temperature": 0.5,
			"max_tokens":  150,
		}
		if bodyBytes, err := json.Marshal(payload); err == nil {
			if req, err := http.NewRequestWithContext(ctx, "POST", groqCompletionsURL, bytes.NewReader(bodyBytes)); err == nil {
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+visionKey)
				if resp, err := g.httpClient.Do(req); err == nil {
					respBytes, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						var groqResp struct {
							Choices []struct {
								Message struct {
									Content string `json:"content"`
								} `json:"message"`
							} `json:"choices"`
						}
						if json.Unmarshal(respBytes, &groqResp) == nil && len(groqResp.Choices) > 0 && groqResp.Choices[0].Message.Content != "" {
							return groqResp.Choices[0].Message.Content, nil
						}
					}
				}
			}
		}
	}

	if len(g.geminiKeys) > 0 {
		gemKey := nextKey(g.geminiKeys, &g.geminiIdx)
		payload := map[string]interface{}{
			"model": g.geminiModel,
			"messages": []map[string]interface{}{
				{
					"role": "user",
					"content": []map[string]interface{}{
						{"type": "text", "text": promptText},
						{"type": "image_url", "image_url": map[string]string{"url": dataURL}},
					},
				},
			},
			"max_tokens": 150,
		}
		if bodyBytes, err := json.Marshal(payload); err == nil {
			if req, err := http.NewRequestWithContext(ctx, "POST", geminiCompletionsURL, bytes.NewReader(bodyBytes)); err == nil {
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+gemKey)
				if resp, err := g.httpClient.Do(req); err == nil {
					respBytes, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						var gemResp struct {
							Choices []struct {
								Message struct {
									Content string `json:"content"`
								} `json:"message"`
							} `json:"choices"`
						}
						if json.Unmarshal(respBytes, &gemResp) == nil && len(gemResp.Choices) > 0 && gemResp.Choices[0].Message.Content != "" {
							return gemResp.Choices[0].Message.Content, nil
						}
					}
				}
			}
		}
	}

	return "", fmt.Errorf("no vision choices returned")
}
