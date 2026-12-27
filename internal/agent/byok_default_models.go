package agent

import (
	"strings"
)

func DefaultBYOKModels(providerType string) []ModelInfo {
	switch strings.ToLower(providerType) {
	case ProviderOpenAI:
		return []ModelInfo{
			{
				ID: "gpt-6.1-sol", Name: "gpt-6.1-sol", DisplayName: "OpenAI GPT-6.1 Sol",
				Description: "High-performance agentic coding and professional workflows with reasoning effort control",
				Provider:    ProviderOpenAI, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: true, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "gpt-6-astra", Name: "gpt-6-astra", DisplayName: "OpenAI GPT-6 Astra",
				Description: "Frontier flagship intelligence for complex multi-step scientific and engineering challenges",
				Provider:    ProviderOpenAI, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "gpt-6-luna", Name: "gpt-6-luna", DisplayName: "OpenAI GPT-6 Luna",
				Description: "Ultra-fast, cost-efficient model for lightweight automation and tool calling",
				Provider:    ProviderOpenAI, InputTokenLimit: 1000000, OutputTokenLimit: 32768,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "o3-mini", Name: "o3-mini", DisplayName: "OpenAI o3-mini",
				Description: "High-intelligence reasoning model with competitive speed",
				Provider:    ProviderOpenAI, InputTokenLimit: 200000, OutputTokenLimit: 100000,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "o1", Name: "o1", DisplayName: "OpenAI o1 Reasoning",
				Description: "Deep reasoning model designed for complex multi-step reasoning",
				Provider:    ProviderOpenAI, InputTokenLimit: 200000, OutputTokenLimit: 100000,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "gpt-4.5-preview", Name: "gpt-4.5-preview", DisplayName: "OpenAI GPT-4.5 Preview",
				Description: "Scaled frontier intelligence with broad world knowledge and reduced hallucinations",
				Provider:    ProviderOpenAI, InputTokenLimit: 128000, OutputTokenLimit: 16384,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "gpt-4o", Name: "gpt-4o", DisplayName: "OpenAI GPT-4o",
				Description: "Omni model with multimodal capabilities",
				Provider:    ProviderOpenAI, InputTokenLimit: 128000, OutputTokenLimit: 4096,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "gpt-4o-mini", Name: "gpt-4o-mini", DisplayName: "OpenAI GPT-4o Mini",
				Description: "Cost-efficient lightweight intelligence for fast lightweight tasks",
				Provider:    ProviderOpenAI, InputTokenLimit: 128000, OutputTokenLimit: 4096,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
		}
	case ProviderDeepSeek:
		return []ModelInfo{
			{
				ID: "deepseek-chat", Name: "deepseek-chat", DisplayName: "DeepSeek V3 (Chat)",
				Description: "Next-gen general-purpose MoE chat model with 671B parameters",
				Provider:    ProviderDeepSeek, InputTokenLimit: 64000, OutputTokenLimit: 8192,
				IsDefault: true, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "deepseek-reasoner", Name: "deepseek-reasoner", DisplayName: "DeepSeek R1 (Reasoner)",
				Description: "First-generation reasoning model trained via large-scale reinforcement learning",
				Provider:    ProviderDeepSeek, InputTokenLimit: 64000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
		}
	case ProviderAnthropic:
		return []ModelInfo{
			{
				ID: "claude-sonnet-5-5", Name: "claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5",
				Description: "Frontier workhorse model for coding, analysis, and responsive agentic loops",
				Provider:    ProviderAnthropic, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: true, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-opus-5-5", Name: "claude-opus-5-5", DisplayName: "Claude Opus 5.5",
				Description: "Heavy-duty agentic coding and deep professional reasoning",
				Provider:    ProviderAnthropic, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-fable-5-2", Name: "claude-fable-5-2", DisplayName: "Claude Fable 5.2",
				Description: "Top-tier cutting-edge reasoning and complex multi-step agentic problem solving",
				Provider:    ProviderAnthropic, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-haiku-5-5", Name: "claude-haiku-5-5", DisplayName: "Claude Haiku 5.5",
				Description: "High-volume, low-latency model for rapid sub-agent routing and execution",
				Provider:    ProviderAnthropic, InputTokenLimit: 1000000, OutputTokenLimit: 32768,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-sonnet-4-6", Name: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6 (Thinking)",
				Description: "Frontier coding and vision reasoning with thinking",
				Provider:    ProviderAnthropic, InputTokenLimit: 1000000, OutputTokenLimit: 65536,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-opus-4-6-thinking", Name: "claude-opus-4-6-thinking", DisplayName: "Claude Opus 4.6 (Thinking)",
				Description: "Deepest reasoning with vision and extended thinking",
				Provider:    ProviderAnthropic, InputTokenLimit: 1000000, OutputTokenLimit: 65536,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-3-7-sonnet-20250219", Name: "claude-3-7-sonnet-20250219", DisplayName: "Claude 3.7 Sonnet",
				Description: "Leading hybrid reasoning model with adjustable thinking modes",
				Provider:    ProviderAnthropic, InputTokenLimit: 200000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-3-5-sonnet-20241022", Name: "claude-3-5-sonnet-20241022", DisplayName: "Claude 3.5 Sonnet",
				Description: "High-intelligence model with industry-leading code and vision",
				Provider:    ProviderAnthropic, InputTokenLimit: 200000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-3-5-haiku-20241022", Name: "claude-3-5-haiku-20241022", DisplayName: "Claude 3.5 Haiku",
				Description: "Fastest Claude model for responsive, low-latency agent tasks",
				Provider:    ProviderAnthropic, InputTokenLimit: 200000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "claude-3-opus-20240229", Name: "claude-3-opus-20240229", DisplayName: "Claude 3 Opus",
				Description: "Deep analytical and writing model for complex tasks",
				Provider:    ProviderAnthropic, InputTokenLimit: 200000, OutputTokenLimit: 4096,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
		}
	case ProviderGrok, ProviderXAI:
		return []ModelInfo{
			{
				ID: "grok-4.7", Name: "grok-4.7", DisplayName: "xAI Grok 4.7 (Reasoning)",
				Description: "Primary flagship for complex tasks, advanced self-correction, and encrypted reasoning traces",
				Provider:    ProviderGrok, InputTokenLimit: 262144, OutputTokenLimit: 32768,
				IsDefault: true, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "grok-4.5", Name: "grok-4.5", DisplayName: "xAI Grok 4.5",
				Description: "High-capability flagship text and agentic coding model",
				Provider:    ProviderGrok, InputTokenLimit: 262144, OutputTokenLimit: 16384,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "grok-4.20", Name: "grok-4.20", DisplayName: "xAI Grok 4.20",
				Description: "High-performance variant optimized for long-horizon agentic tool calling",
				Provider:    ProviderGrok, InputTokenLimit: 262144, OutputTokenLimit: 16384,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "grok-3", Name: "grok-3", DisplayName: "xAI Grok 3 (Reasoning)",
				Description: "Foundational frontier reasoning and deep multi-step coding model",
				Provider:    ProviderGrok, InputTokenLimit: 131072, OutputTokenLimit: 16384,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "grok-3-mini", Name: "grok-3-mini", DisplayName: "xAI Grok 3 Mini",
				Description: "Fast, cost-efficient reasoning model for agentic workflows",
				Provider:    ProviderGrok, InputTokenLimit: 131072, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "grok-2-latest", Name: "grok-2-latest", DisplayName: "xAI Grok 2",
				Description: "Advanced reasoning model with real-time knowledge and image understanding",
				Provider:    ProviderGrok, InputTokenLimit: 131072, OutputTokenLimit: 4096,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "grok-2-vision-1212", Name: "grok-2-vision-1212", DisplayName: "xAI Grok 2 Vision",
				Description: "Multimodal visual reasoning and document understanding",
				Provider:    ProviderGrok, InputTokenLimit: 32768, OutputTokenLimit: 4096,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "grok-beta", Name: "grok-beta", DisplayName: "xAI Grok Beta",
				Description: "High-speed conversational model by xAI",
				Provider:    ProviderGrok, InputTokenLimit: 131072, OutputTokenLimit: 4096,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
		}
	case ProviderOpenRouter:
		return []ModelInfo{
			{
				ID: "deepseek/deepseek-r1", Name: "deepseek/deepseek-r1", DisplayName: "OpenRouter DeepSeek R1",
				Description: "Universal open routing to DeepSeek R1 reasoning engine",
				Provider:    ProviderOpenRouter, InputTokenLimit: 64000, OutputTokenLimit: 8192,
				IsDefault: true, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "openai/gpt-6.1-sol", Name: "openai/gpt-6.1-sol", DisplayName: "OpenRouter OpenAI GPT-6.1 Sol",
				Description: "Universal routing to OpenAI GPT-6.1 Sol workhorse model",
				Provider:    ProviderOpenRouter, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "anthropic/claude-sonnet-5.5", Name: "anthropic/claude-sonnet-5.5", DisplayName: "OpenRouter Claude Sonnet 5.5",
				Description: "Universal routing to Claude Sonnet 5.5",
				Provider:    ProviderOpenRouter, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "anthropic/claude-fable-5.2", Name: "anthropic/claude-fable-5.2", DisplayName: "OpenRouter Claude Fable 5.2",
				Description: "Universal routing to top-tier Claude Fable 5.2",
				Provider:    ProviderOpenRouter, InputTokenLimit: 1000000, OutputTokenLimit: 131072,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "google/gemini-4-neon", Name: "google/gemini-4-neon", DisplayName: "OpenRouter Gemini 4 Neon",
				Description: "Universal routing to Gemini 4 Neon balanced flagship",
				Provider:    ProviderOpenRouter, InputTokenLimit: 1000000, OutputTokenLimit: 65536,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
			{
				ID: "openai/gpt-4o", Name: "openai/gpt-4o", DisplayName: "OpenRouter OpenAI GPT-4o",
				Description: "Universal routing to OpenAI GPT-4o omni model",
				Provider:    ProviderOpenRouter, InputTokenLimit: 128000, OutputTokenLimit: 4096,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
		}
	case ProviderOpenCode:
		// OpenCode uses the user's own endpoint (custom base URL). These entries
		// only keep the settings picker usable when that endpoint cannot answer.
		return []ModelInfo{
			{
				ID: "deepseek-flash", Name: "deepseek-flash", DisplayName: "OpenCode · deepseek-flash",
				Description: "Fast DeepSeek workhorse model served by the configured OpenCode endpoint",
				Provider:    ProviderOpenCode, InputTokenLimit: 128000, OutputTokenLimit: 8192,
				IsDefault: true, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "deepseek-v4-flash", Name: "deepseek-v4-flash", DisplayName: "OpenCode · deepseek-v4-flash",
				Description: "DeepSeek V4 flash model served by the configured OpenCode endpoint",
				Provider:    ProviderOpenCode, InputTokenLimit: 128000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "deepseek-v4-pro", Name: "deepseek-v4-pro", DisplayName: "OpenCode · deepseek-v4-pro",
				Description: "DeepSeek V4 reasoning model served by the configured OpenCode endpoint",
				Provider:    ProviderOpenCode, InputTokenLimit: 256000, OutputTokenLimit: 16384,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				// Served by the OpenCode CLI's own provider, not the account endpoint,
				// so it is listed here with its real capability instead of being
				// judged by its name. Free, so it is a capacity fallback.
				ID: "subq-savant-1.4-free", Name: "subq-savant-1.4-free", DisplayName: "OpenCode · SubQ Savant (free)",
				Description: "Free OpenCode-hosted model; reads images and text",
				Provider:    ProviderOpenCode, InputTokenLimit: 128000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: true,
				Capabilities: ModelCapabilities{Vision: true, SupportsVision: true},
			},
		}
	case ProviderGroq:
		return []ModelInfo{
			{
				ID: "llama-3.3-70b-versatile", Name: "llama-3.3-70b-versatile", DisplayName: "Groq LLaMA 3.3 70B",
				Description: "Ultra-fast inference speed via Groq LPU hardware",
				Provider:    ProviderGroq, InputTokenLimit: 128000, OutputTokenLimit: 8192,
				IsDefault: true, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "deepseek-r1-distill-llama-70b", Name: "deepseek-r1-distill-llama-70b", DisplayName: "Groq DeepSeek R1 Distill",
				Description: "DeepSeek R1 distilled into LLaMA 70B on Groq LPUs",
				Provider:    ProviderGroq, InputTokenLimit: 128000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
		}
	case ProviderOllama:
		return []ModelInfo{
			{
				ID: "llama3", Name: "llama3", DisplayName: "Ollama LLaMA 3 (Local)",
				Description: "Local open-weights model running on host Ollama instance",
				Provider:    ProviderOllama, InputTokenLimit: 8192, OutputTokenLimit: 4096,
				IsDefault: true, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "deepseek-r1:8b", Name: "deepseek-r1:8b", DisplayName: "Ollama DeepSeek R1 8B (Local)",
				Description: "Local distilled reasoning model",
				Provider:    ProviderOllama, InputTokenLimit: 32000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
			{
				ID: "qwen2.5-coder", Name: "qwen2.5-coder", DisplayName: "Ollama Qwen 2.5 Coder (Local)",
				Description: "Local coding intelligence for agent tasks",
				Provider:    ProviderOllama, InputTokenLimit: 32000, OutputTokenLimit: 8192,
				IsDefault: false, SupportsVision: false,
				Capabilities: ModelCapabilities{Vision: false, SupportsVision: false},
			},
		}
	default:
		return []ModelInfo{
			{
				ID: "default", Name: "default", DisplayName: strings.ToUpper(providerType) + " Model",
				Provider: providerType, InputTokenLimit: 32000, OutputTokenLimit: 4096,
				IsDefault: true, SupportsVision: false,
			},
		}
	}
}

// RegisterBYOKProviders registers all standard BYOK providers into a ProviderRegistry.
func RegisterBYOKProviders(reg *ProviderRegistry) {
	if reg == nil {
		return
	}
	reg.Register(ProviderOpenAI, NewUniversalBYOKProvider(ProviderOpenAI))
	reg.Register(ProviderDeepSeek, NewUniversalBYOKProvider(ProviderDeepSeek))
	reg.Register(ProviderAnthropic, NewUniversalBYOKProvider(ProviderAnthropic))
	reg.Register("claude", NewUniversalBYOKProvider(ProviderAnthropic))
	reg.Register(ProviderGrok, NewUniversalBYOKProvider(ProviderGrok))
	reg.Register(ProviderXAI, NewUniversalBYOKProvider(ProviderGrok))
	reg.Register(ProviderOpenRouter, NewUniversalBYOKProvider(ProviderOpenRouter))
	reg.Register(ProviderOpenCode, NewUniversalBYOKProvider(ProviderOpenCode))
	reg.Register(ProviderGroq, NewUniversalBYOKProvider(ProviderGroq))
	reg.Register(ProviderOllama, NewUniversalBYOKProvider(ProviderOllama))
}
