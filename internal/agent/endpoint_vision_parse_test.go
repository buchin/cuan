package agent

import (
	"testing"
)

// A gateway declares image input per model. This one publishes
// `"supports_vision": true` for the models its own list shows with a Vision tag:
//
//	{"id":"apimurah/deepseek-v4.1-flash-1017","mode":"chat","supports_vision":true}
//
// The struct had no field for it, so every model came back text-only — 44 models,
// all vision=false — and routing then skipped that brain for image tasks even
// though the provider said it could read them.
func TestParseEndpointModelListHonoursDeclaredVision(t *testing.T) {
	body := []byte(`{"data":[
		{"id":"apimurah/deepseek-v4.1-flash-1017","mode":"chat","supports_vision":true},
		{"id":"apimurah/deepseek-v4.1-flash-nvfp4","mode":"chat"},
		{"id":"vendor/vision-model","supports_vision":false,"vision":true},
		{"id":"vendor/cap-nested","capabilities":{"vision":true}},
		{"id":"vendor/modality","input_modalities":["text","image"]},
		{"id":"openrouter/free","architecture":{"modality":"text+image->text","input_modalities":["text","image"]}},
		{"id":"vendor/text-only","architecture":{"modality":"text->text","input_modalities":["text"]}}
	]}`)
	got := map[string]bool{}
	for _, m := range parseEndpointModelList(body, ProviderOpenCode) {
		got[m.ID] = m.SupportsVision
	}

	for id, want := range map[string]bool{
		"apimurah/deepseek-v4.1-flash-1017":  true,  // declared true
		"apimurah/deepseek-v4.1-flash-nvfp4": false, // declares nothing, name carries no signal
		"vendor/vision-model":                true,  // alternate key
		"vendor/cap-nested":                  true,  // nested capability block
		"vendor/modality":                    true,  // modality list
		"openrouter/free":                    true,  // OpenRouter architecture block
		"vendor/text-only":                   false, // architecture declares text only
	} {
		if seen, ok := got[id]; !ok {
			t.Fatalf("%s was not parsed", id)
		} else if seen != want {
			t.Fatalf("%s supports_vision = %v, want %v", id, seen, want)
		}
	}
}

// A name that carries the signal is still recognised when nothing is declared.
func TestParseEndpointModelListFallsBackToName(t *testing.T) {
	body := []byte(`{"data":[{"id":"gpt-4o"}]}`)
	models := parseEndpointModelList(body, ProviderOpenCode)
	if len(models) != 1 || !models[0].SupportsVision {
		t.Fatalf("a vision-capable name must still be recognised: %+v", models)
	}
}
