package services

import (
	"context"
	"fmt"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
)

// ChatMessage represents a single role/content turn for LLM requests.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// AIService wraps the official openai-go SDK and works with OpenAI, OpenRouter,
// Groq, DeepSeek, or Ollama via BaseURL.
type AIService struct {
	client    *openai.Client
	Model     string
	MaxTokens int64
}

// NewAIService constructs an AIService; when apiKey is empty it stays disabled gracefully.
func NewAIService(apiKey, baseURL, model string, maxTokens int) *AIService {
	if model == "" {
		model = "openai/gpt-4o-mini"
	}
	if maxTokens <= 0 {
		maxTokens = 2048
	}
	if apiKey == "" {
		return &AIService{Model: model, MaxTokens: int64(maxTokens)}
	}
	opts := []option.RequestOption{option.WithAPIKey(apiKey)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	c := openai.NewClient(opts...)
	return &AIService{
		client:    &c,
		Model:     model,
		MaxTokens: int64(maxTokens),
	}
}

// Enabled reports whether an AI API key is configured.
func (a *AIService) Enabled() bool {
	return a != nil && a.client != nil
}

// Complete runs a non-streaming chat completion and returns (text, totalTokens, err).
func (a *AIService) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, int, error) {
	if !a.Enabled() {
		return "", 0, fmt.Errorf("AI provider is not configured (set AI_API_KEY)")
	}
	msgs := []openai.ChatCompletionMessageParamUnion{}
	if systemPrompt != "" {
		msgs = append(msgs, openai.SystemMessage(systemPrompt))
	}
	msgs = append(msgs, openai.UserMessage(userPrompt))

	resp, err := a.client.Chat.Completions.New(ctx, openai.ChatCompletionNewParams{
		Model:     openai.ChatModel(a.Model),
		MaxTokens: openai.Int(a.MaxTokens),
		Messages:  msgs,
	})
	if err != nil {
		return "", 0, err
	}
	if len(resp.Choices) == 0 {
		return "", int(resp.Usage.TotalTokens), nil
	}
	return resp.Choices[0].Message.Content, int(resp.Usage.TotalTokens), nil
}

// Stream runs a streaming chat completion and invokes onDelta for each text chunk.
func (a *AIService) Stream(ctx context.Context, messages []ChatMessage, onDelta func(chunk string) error) error {
	if !a.Enabled() {
		return fmt.Errorf("AI provider is not configured (set AI_API_KEY)")
	}
	params := make([]openai.ChatCompletionMessageParamUnion, 0, len(messages))
	for _, m := range messages {
		switch m.Role {
		case "system":
			params = append(params, openai.SystemMessage(m.Content))
		case "assistant":
			params = append(params, openai.AssistantMessage(m.Content))
		default:
			params = append(params, openai.UserMessage(m.Content))
		}
	}

	stream := a.client.Chat.Completions.NewStreaming(ctx, openai.ChatCompletionNewParams{
		Model:     openai.ChatModel(a.Model),
		MaxTokens: openai.Int(a.MaxTokens),
		Messages:  params,
	})
	defer func() { _ = stream.Close() }()

	for stream.Next() {
		chunk := stream.Current()
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			if err := onDelta(chunk.Choices[0].Delta.Content); err != nil {
				return err
			}
		}
	}
	return stream.Err()
}
