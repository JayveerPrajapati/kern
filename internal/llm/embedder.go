package llm

import (
	"context"
	"os"
	"time"

	"github.com/JayveerPrajapati/kern/internal/accel"
)

// Embedder adapts a provider-neutral [Provider] to the single-method embedder
// signature used by docsearch.Embedder and intel.SymbolEmbedder (EmbedText).
// Embedding is Ollama-local by default; the factory can back it with a remote
// OpenAI-compatible embedder via the environment. When the optional Rust
// kern-accel sidecar is installed, its offline embed_batch provider is tried
// first (KERN_ACCEL=0 disables it).
type Embedder struct {
	p      Provider
	ollama *OllamaProvider
}

// NewEmbedder returns an embedder backed by the provider the factory selects.
func NewEmbedder() *Embedder {
	p, err := NewProvider()
	if err != nil {
		p = NewOllamaProvider()
	}
	if op, ok := p.(*OllamaProvider); ok {
		return &Embedder{p: p, ollama: op}
	}
	return &Embedder{p: p}
}

// embedTimeout bounds a single embedding HTTP call so a multi-thousand-chunk
// index can never block indefinitely behind a hung embedder.
const embedTimeout = 20 * time.Second

// accelEmbedModel is the model id sent to kern-accel's embed_batch.
func accelEmbedModel() string {
	if m := os.Getenv("KERN_ACCEL_EMBED_MODEL"); m != "" {
		return m
	}
	return "bge-small-en-v1.5"
}

// EmbedText embeds a single text. Errors are returned only when the backing
// provider actually fails; callers keep their deterministic fallback. Each call
// is bound by embedTimeout so an unresponsive server cannot stall a caller for
// chunksA-60s.
func (e *Embedder) EmbedText(text string) ([]float32, error) {
	ctx, cancel := context.WithTimeout(context.Background(), embedTimeout)
	defer cancel()
	if accel.Enabled() {
		if vecs, err := accel.EmbedBatch(ctx, accelEmbedModel(), []string{text}); err == nil && len(vecs) == 1 && len(vecs[0]) > 0 {
			return vecs[0], nil
		}
	}
	return e.p.Embed(ctx, text)
}

// batchProvider is implemented by providers that embed many texts in a single
// request (Ollama's /api/embed input array). Embedder uses it when available
// and otherwise falls back to one request per text.
type batchProvider interface {
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
}

// EmbedBatch embeds many texts. When kern-accel is installed its offline
// embed_batch provider is tried first; otherwise when the backing provider
// supports it (Ollama) the whole batch is one HTTP request bound by a single
// embedTimeout; otherwise each text falls back to EmbedText's per-call
// timeout. Indexing a multi-thousand-chunk corpus therefore costs one
// round-trip, not thousands.
func (e *Embedder) EmbedBatch(texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if accel.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), embedTimeout)
		vecs, err := accel.EmbedBatch(ctx, accelEmbedModel(), texts)
		cancel()
		if err == nil && len(vecs) == len(texts) {
			return vecs, nil
		}
	}
	if bp, ok := e.p.(batchProvider); ok {
		ctx, cancel := context.WithTimeout(context.Background(), embedTimeout)
		defer cancel()
		return bp.EmbedBatch(ctx, texts)
	}
	vecs := make([][]float32, len(texts))
	for i, t := range texts {
		v, err := e.EmbedText(t)
		if err != nil {
			return nil, err
		}
		vecs[i] = v
	}
	return vecs, nil
}

// Available reports whether the backing embedder can be reached. For the local
// Ollama backend it probes the server (matching the historical CLI check); for
// a remote provider it reports true (the caller assumes configuration intent).
func (e *Embedder) Available() bool {
	if e.ollama != nil {
		return e.ollama.client.Available()
	}
	return true
}

// HasEmbeddingModel reports whether the embedding model is installed/usable.
// For Ollama it checks /api/tags; for remote providers it reports true.
func (e *Embedder) HasEmbeddingModel() bool {
	if e.ollama != nil {
		return e.ollama.client.HasEmbeddingModel()
	}
	return true
}
