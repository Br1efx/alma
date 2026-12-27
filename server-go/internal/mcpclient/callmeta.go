package mcpclient

import (
	"context"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// CallModelMetaKey is the MCP tools/call params._meta key that carries the
// originating model identity when a server opts in via sendModelMetadata.
const CallModelMetaKey = "alma.now/model"

// CallModel identifies the model that originated an MCP tool call.
type CallModel struct {
	ModelID   string
	ModelName string
}

type callModelKey struct{}
type callMetaKey struct{}

// WithCallModel returns ctx carrying the originating model for MCP tools/call
// requests made under it. An empty ModelID leaves ctx unchanged.
func WithCallModel(ctx context.Context, model CallModel) context.Context {
	id := strings.TrimSpace(model.ModelID)
	if id == "" {
		return ctx
	}
	name := strings.TrimSpace(model.ModelName)
	if name == "" {
		name = id
	}
	return context.WithValue(ctx, callModelKey{}, CallModel{ModelID: id, ModelName: name})
}

// CallModelFromContext returns the originating model on ctx, if known.
func CallModelFromContext(ctx context.Context) (CallModel, bool) {
	if ctx == nil {
		return CallModel{}, false
	}
	m, ok := ctx.Value(callModelKey{}).(CallModel)
	if !ok || m.ModelID == "" {
		return CallModel{}, false
	}
	return m, true
}

// WithCallMeta returns ctx carrying existing MCP tools/call params._meta entries
// to preserve on requests made under it.
func WithCallMeta(ctx context.Context, meta *jsonx.Object) context.Context {
	if meta == nil || meta.Len() == 0 {
		return ctx
	}
	return context.WithValue(ctx, callMetaKey{}, meta)
}

// CallMetaFromContext returns any existing _meta object attached to ctx.
func CallMetaFromContext(ctx context.Context) *jsonx.Object {
	if ctx == nil {
		return nil
	}
	m, _ := ctx.Value(callMetaKey{}).(*jsonx.Object)
	return m
}

// buildCallMeta merges optional caller _meta with the model metadata entry when
// enabled and known, without mutating existing. Returns nil when empty.
func buildCallMeta(existing *jsonx.Object, model CallModel, hasModel, sendModelMeta bool) *jsonx.Object {
	var out *jsonx.Object
	if existing != nil && existing.Len() > 0 {
		out = jsonx.NewObject()
		for _, k := range existing.Keys() {
			out.Set(k, existing.Val(k))
		}
	}
	if sendModelMeta && hasModel && strings.TrimSpace(model.ModelID) != "" {
		if out == nil {
			out = jsonx.NewObject()
		}
		id := strings.TrimSpace(model.ModelID)
		name := strings.TrimSpace(model.ModelName)
		if name == "" {
			name = id
		}
		mo := jsonx.NewObject()
		mo.Set("modelId", id)
		mo.Set("modelName", name)
		out.Set(CallModelMetaKey, mo)
	}
	if out == nil || out.Len() == 0 {
		return nil
	}
	return out
}
