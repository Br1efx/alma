package herdr

import (
	"context"
	"slices"
	"strings"
)

// G159: what the leads' host (server/g159_leadgo.go) reads of herdr.

// DefaultAgent is server.ts's defaultAgent: the coding agent a new herdr
// chat starts with.
func (s *Service) DefaultAgent(ctx context.Context) string { return s.defaultAgent(ctx) }

// AgentInstalled is default-agent.ts's agentInstalled.
func AgentInstalled(agent string) bool { return agentInstalled(agent) }

// OpencodeModelEfforts reports the variant/effort levels OpenCode supports for
// model in cwd (or OpenCode's current default model when model is "").
// ok is false when OpenCode's model list is not cached or does not contain the
// model; ok is true with an empty slice when OpenCode 1 is installed or the
// model has no variants.
func (s *Service) OpencodeModelEfforts(cwd, model string) ([]string, bool) {
	if s == nil {
		return nil, false
	}
	roots := s.modelRoots(cwd)
	list := s.effortModels("opencode", roots)
	if len(list) == 0 {
		return nil, false
	}
	if !opencodeSwitches(list) {
		return []string{}, true
	}
	target := strings.TrimSpace(model)
	if target == "" {
		target = AgentCurrentWithModels("opencode", roots, list).Model
	}
	if target == "" {
		return nil, false
	}
	m := findAgentModel(list, target)
	if m == nil {
		return nil, false
	}
	if !m.HasEfforts {
		return []string{}, true
	}
	return slices.Clone(m.Efforts), true
}
