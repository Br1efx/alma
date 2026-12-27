package providers

import (
	"context"
	"database/sql"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// modelDisplayName is electron/model-display-name.ts modelDisplayName: the
// name GET /api/models gives a stored model. Magpie writes each model's
// name as its label, "<name> · <source>"; a routing group with no name of
// its own came out as " · routing group", so three groups were three
// identical rows (X: @Orz_C). A blank name, or only the " · <source>"
// half, gets the id in its place: the group's own id ("fast" of
// group/fast) before "· routing group", the whole id otherwise.
func modelDisplayName(name any, id string) string {
	s, _ := name.(string)
	n := strings.TrimSpace(s)
	if n == "" {
		return shortModelName(id)
	}
	rest, ok := strings.CutPrefix(n, "·")
	if !ok {
		return shortModelName(n)
	}
	source := strings.TrimSpace(rest)
	if source == "" {
		return shortModelName(id)
	}
	base := shortModelName(id)
	if slash := strings.LastIndex(id, "/"); strings.EqualFold(source, "routing group") && slash >= 0 && slash < len(id)-1 {
		base = id[slash+1:]
	}
	return base + " · " + source
}

// ModelDisplayName is modelDisplayName for the other packages.
func ModelDisplayName(name any, id string) string { return modelDisplayName(name, id) }

// ModelDisplayNameFromRow resolves modelID's display name from a provider row's
// availableModels list, falling back to ModelDisplayName("", modelID).
func ModelDisplayNameFromRow(row *jsonx.Object, modelID string) string {
	if modelID == "" {
		return ""
	}
	if row != nil {
		if list, ok := row.Val("availableModels").([]any); ok {
			for _, item := range list {
				m, ok := jsonx.AsObject(item)
				if !ok {
					continue
				}
				if id, _ := m.Val("id").(string); id == modelID {
					return ModelDisplayName(m.Val("name"), modelID)
				}
			}
		}
	}
	return ModelDisplayName("", modelID)
}

// ModelDisplayNameFromDB resolves modelID's display name from the providers
// table when only providerID and modelID are available.
func ModelDisplayNameFromDB(ctx context.Context, db *sql.DB, providerID, modelID string) string {
	if modelID == "" {
		return ""
	}
	if db != nil && providerID != "" {
		var raw sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT available_models FROM providers WHERE id = ?`, providerID).Scan(&raw); err == nil && raw.Valid && raw.String != "" {
			if v, err := jsonx.Parse([]byte(raw.String)); err == nil {
				if list, ok := v.([]any); ok {
					for _, item := range list {
						m, ok := jsonx.AsObject(item)
						if !ok {
							continue
						}
						if id, _ := m.Val("id").(string); id == modelID {
							return ModelDisplayName(m.Val("name"), modelID)
						}
					}
				}
			}
		}
	}
	return ModelDisplayName("", modelID)
}

// shortModelName takes the resource path off a name: Fireworks lists its models
// as "accounts/fireworks/models/<name>" and its routers as
// "accounts/fireworks/routers/<name>", thirty characters that say nothing,
// so a narrow row was cut before the part that tells two models apart
// (Discord: jjb). A router says that it is one, as a model may have the same
// name; another account's model keeps the account ("me/my-tune"). Any other
// name is returned as it is.
func shortModelName(name string) string {
	rest, ok := strings.CutPrefix(name, "accounts/")
	if !ok {
		return name
	}
	account, rest, _ := strings.Cut(rest, "/")
	kind, model, _ := strings.Cut(rest, "/")
	if account == "" || model == "" || kind != "models" && kind != "routers" {
		return name
	}
	if account != "fireworks" {
		model = account + "/" + model
	}
	if kind == "routers" {
		model += " · router"
	}
	return model
}
