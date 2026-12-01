package aiservices

import (
	"context"
	"encoding/json"
	"strings"

	"cloud.google.com/go/auth/credentials"
	"github.com/cloudwego/eino-ext/components/model/gemini"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/pkg/errors"
	"google.golang.org/genai"
)

const (
	vertexAIFastModelId      = "gemini-2.5-flash"
	vertexAIReasoningModelId = "gemini-2.5-pro"
)

type VertexAIModelConfig struct {
	Project         string
	Location        string
	CredentialsFile string
	// ResponseSchema is a OpenAPI v3 Schema which LLM will use as reference to generate JSON output
	// It helps in manual JSON schema definition in txt prompts
	ResponseSchema *openapi3.Schema
}

type googleVertexAIModel struct {
	baseModel model.ToolCallingChatModel
	modelId   string
}

var _ LLM = &googleVertexAIModel{}
var _ Model = &googleVertexAIModel{}

func newVertexAIChatModel(modelId string, config VertexAIModelConfig) (LLM, error) {
	if config.Project == "" {
		return nil, NewInvalidConfigError(GoogleVertex, "project is required for Vertex AI model")
	}

	if config.Location == "" {
		return nil, NewInvalidConfigError(GoogleVertex, "location is required for Vertex AI model")
	}

	// Load credentials from a service account key file
	creds, err := credentials.DetectDefault(&credentials.DetectOptions{
		CredentialsFile: config.CredentialsFile,
		Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
	})

	if err != nil {
		err := errors.Wrap(err, "failed to load credentials for vertex ai model")
		return nil, NewAuthenticationError(GoogleVertex, err.Error())
	}

	client, err := genai.NewClient(context.Background(), &genai.ClientConfig{
		Project:     config.Project,
		Location:    config.Location,
		Backend:     genai.BackendVertexAI,
		Credentials: creds,
	})

	if err != nil {
		err := errors.Wrap(err, "failed to create gemini client")
		return nil, NewAuthenticationError(GoogleVertex, err.Error())
	}

	geminiConfig := &gemini.Config{
		Model:  modelId,
		Client: client,
	}
	if config.ResponseSchema != nil {
		responseSchema, err := toJSONSchema(config.ResponseSchema)
		if err != nil {
			return nil, errors.Wrap(err, "failed to convert the response schema")
		}
		geminiConfig.ResponseJSONSchema = responseSchema
	}

	// Create and configure ChatModel
	chatModel, err := gemini.NewChatModel(context.Background(), geminiConfig)

	if err != nil {
		err := errors.Wrap(err, "failed to create gemini chat model")
		return nil, NewAuthenticationError(GoogleVertex, err.Error())
	}

	return &googleVertexAIModel{
		baseModel: chatModel,
		modelId:   modelId,
	}, nil
}

func (g googleVertexAIModel) GetProviderID() ModelProviderIdentifier {
	return GoogleVertex
}

func (g googleVertexAIModel) GetId() string {
	return g.modelId
}

func (g googleVertexAIModel) GenerateSingle(ctx context.Context, req LLMGenerationRequest, opts ...inferenceOptionFn) (string, error) {
	generateOptions := modelInferenceOptionsToEinoModelOptions(opts)

	metricAiServicesLlmGenerationTotal.WithLabels(map[string]string{
		"provider": string(GoogleVertex),
		"model":    g.GetId(),
	}).Inc()

	if req.SystemPrompt == "" {
		return "", NewInvalidConfigError(GoogleVertex, "system prompt is required for Vertex AI model")
	}

	if req.UserPrompt == "" {
		return "", NewInvalidRequestError(GoogleVertex, g.GetId(), "user prompt is required for Vertex AI model")
	}

	modifiedReq, err := guardedPrompt(req)
	if err != nil {
		return "", NewInvalidRequestError(GoogleVertex, g.GetId(), "failed to harden prompt: "+err.Error())
	}

	response, err := g.baseModel.Generate(ctx, []*schema.Message{
		{
			Role:    schema.System,
			Content: modifiedReq.systemPrompt,
		},
		{
			Role:    schema.User,
			Content: modifiedReq.userPrompt,
		},
	}, generateOptions...)

	if err != nil {
		metricAiServicesLlmGenerationErrors.WithLabels(map[string]string{
			"provider": string(GoogleVertex),
			"model":    g.GetId(),
		}).Inc()

		if strings.Contains(err.Error(), "exceeds the maximum number of tokens allowed") {
			return "", NewTokenLimitError(GoogleVertex, g.GetId(), err.Error())
		}

		err = errors.Wrap(err, "error generating response from Eino Vertex AI LLM")
		return "", NewModelUnavailableError(GoogleVertex, g.GetId(), err.Error())
	}

	return flattenResponseMessage(response), nil
}

// toJSONSchema converts the OpenAPI schema of a response to the JSON Schema
// that the gemini model takes. GenerateOpenAPISchemaForLLMResponse emits only
// keywords that the two formats write alike in JSON, such as type,
// properties, items, required and additionalProperties, so a JSON round trip
// carries them. The anthropic model sends the same JSON.
func toJSONSchema(s *openapi3.Schema) (*jsonschema.Schema, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}

	var out jsonschema.Schema
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}

	return &out, nil
}
