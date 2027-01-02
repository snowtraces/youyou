package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMessageMarshalBackwardCompatibleAndMultimodal(t *testing.T) {
	plain := Message{Role: RoleUser, Content: "hello"}
	raw, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"role":"user","content":"hello"}` {
		t.Fatalf("plain marshal = %s", string(raw))
	}

	var decodedPlain Message
	if err := json.Unmarshal(raw, &decodedPlain); err != nil {
		t.Fatal(err)
	}
	if decodedPlain.Content != "hello" || len(decodedPlain.Parts) != 0 {
		t.Fatalf("plain unmarshal = %+v", decodedPlain)
	}

	multi := Message{
		Role: RoleUser,
		Parts: []ContentPart{
			{Type: ContentPartText, Text: "describe"},
			{Type: ContentPartImageURL, ImageURL: &ImageURL{URL: "data:image/jpeg;base64,abc", Detail: "low"}},
		},
	}
	mraw, err := json.Marshal(multi)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mraw), `"type":"image_url"`) || !strings.Contains(string(mraw), `"detail":"low"`) {
		t.Fatalf("multimodal marshal = %s", string(mraw))
	}

	var decodedMulti Message
	if err := json.Unmarshal(mraw, &decodedMulti); err != nil {
		t.Fatal(err)
	}
	if len(decodedMulti.Parts) != 2 || decodedMulti.Parts[1].ImageURL == nil || decodedMulti.Parts[1].ImageURL.URL != "data:image/jpeg;base64,abc" {
		t.Fatalf("multimodal unmarshal = %+v", decodedMulti)
	}
}

func TestEncodeImageForModelResizesAndReportsScale(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 2000; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	encoded, err := EncodeImageForModel(buf.Bytes(), ImageBudget{
		MaxDimension: 1000,
		MaxBytes:     256 << 10,
		JPEGQuality:  80,
		Format:       "jpeg",
	})
	if err != nil {
		t.Fatalf("EncodeImageForModel failed: %v", err)
	}
	if encoded.ScaledWidth != 1000 || encoded.ScaledHeight != 500 {
		t.Fatalf("scaled size = %dx%d, want 1000x500", encoded.ScaledWidth, encoded.ScaledHeight)
	}
	if encoded.ScaleX != 2 || encoded.ScaleY != 2 {
		t.Fatalf("scale = %v,%v, want 2,2", encoded.ScaleX, encoded.ScaleY)
	}
	if !strings.HasPrefix(encoded.DataURL, "data:image/jpeg;base64,") {
		t.Fatalf("unexpected data url prefix: %s", encoded.DataURL[:40])
	}
	if encoded.ByteSize > 256<<10 {
		t.Fatalf("byte size %d exceeds budget", encoded.ByteSize)
	}
}

func TestOpenAIClientDetectsVisionUnsupported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"This model does not support image_url content"}}`))
	}))
	defer srv.Close()

	client, err := NewOpenAIClient(OpenAIConfig{BaseURL: srv.URL, Model: "text-only"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), ChatRequest{
		Messages: []Message{{
			Role: RoleUser,
			Parts: []ContentPart{
				{Type: ContentPartText, Text: "what is this?"},
				{Type: ContentPartImageURL, ImageURL: &ImageURL{URL: "data:image/jpeg;base64,AAAA"}},
			},
		}},
	})
	if !errors.Is(err, ErrVisionUnsupported) {
		t.Fatalf("expected ErrVisionUnsupported, got %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected wrapped *APIError, got %v", err)
	}
}
