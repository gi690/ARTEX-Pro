package server

import (
	"log"

	"github.com/wpsec/ARTEX-local/agent"
)

// upgradeVerificationPrompts migrates only exact matches of known built-in defaults.
// SavePrompt appends a version, preserving the previous template in prompt history.
func (s *Server) upgradeVerificationPrompts() {
	if s == nil || s.m == nil || s.m.pg == nil {
		return
	}
	current := agent.BuiltinPromptSeeds()
	for key, candidates := range agent.LegacyBuiltinPromptSeeds() {
		next, ok := current[key]
		if !ok {
			continue
		}
		a, err := s.m.pg.GetAgentByKey(key)
		if err != nil || a == nil {
			log.Printf("[prompts] safe migration skipped for %s: agent lookup: %v", key, err)
			continue
		}
		stored, err := s.m.pg.CurrentPrompt(a.ID)
		if err != nil || stored == "" {
			continue
		}
		matched := false
		for _, legacy := range candidates {
			if stored == legacy {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if _, err := s.m.pg.SavePrompt(a.ID, next, "migrate unchanged built-in prompt to defensive non-destructive default", "system"); err != nil {
			log.Printf("[prompts] safe migration failed for %s: %v", key, err)
			continue
		}
		log.Printf("[prompts] migrated unchanged built-in prompt for %s; previous version retained", key)
	}
}
