package main

// The bridge names a model by its model-store registry id (claude-opus-5-5,
// gpt-6-astra), and effort separately. Devin's catalog — `devin models list
// --format json` — lists one variant per effort (claude-opus-5-5-high), but an
// ACP session takes the two apart (measured on devin 3000.17.16): its "model"
// config option offers one entry per family, at that family's default effort
// (claude-opus-5-5-medium), and its "thought_level" option takes the effort
// (low … max, a list that depends on the model). Choosing a model resets the
// effort to that model's default. The session's own options are the source of
// truth for what this account may use; the catalog only says which family a
// variant belongs to.

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

type devinModelFamily struct {
	FamilyUID string   `json:"family_uid"`
	Slug      string   `json:"slug"`
	Aliases   []string `json:"aliases"`
	Variants  []struct {
		ModelUID string `json:"model_uid"`
		Label    string `json:"label"`
		CostTier string `json:"cost_tier"`
	} `json:"variants"`
}

func loadDevinModelCatalog(devinPath string) ([]devinModelFamily, error) {
	out, err := exec.Command(devinPath, "models", "list", "--format", "json").Output()
	if err != nil {
		return nil, fmt.Errorf("devin models list: %w", err)
	}
	var listing struct {
		Families []devinModelFamily `json:"families"`
	}
	if err := json.Unmarshal(out, &listing); err != nil {
		return nil, fmt.Errorf("decode devin models list: %w", err)
	}
	if len(listing.Families) == 0 {
		return nil, fmt.Errorf("devin models list returned no model families")
	}
	return listing.Families, nil
}

// chooseModelOption picks the session's "model" option entry and the
// effort to send as "thought_level" for a bridge model and effort:
//
//   - A model the option list holds itself ("claude-opus-4-6-thinking") is
//     used as it is.
//   - A catalog variant ("claude-opus-5-5-high") becomes its family's entry,
//     and the rest of its id the effort; an effort asked for alongside must
//     agree with it.
//   - A family ("claude-opus-5-5", by uid or slug) becomes its entry.
//
// An empty effort leaves devin's default for the model. A family the session
// offers no entry for is MODEL_UNAVAILABLE; a model the catalog lacks is an
// error naming what it has.
func chooseModelOption(catalog []devinModelFamily, options []string, model, effort string) (string, string, error) {
	if containsString(options, model) {
		return model, effort, nil
	}
	family, variantEffort, found := findDevinFamily(catalog, model)
	if !found {
		return "", "", fmt.Errorf("devin's model catalog has no %q (families: %v)", model, catalogFamilies(catalog))
	}
	if variantEffort != "" {
		if effort != "" && effort != variantEffort {
			return "", "", fmt.Errorf("model %q is a fixed devin variant and does not match effort %q", model, effort)
		}
		effort = variantEffort
	}
	for _, option := range options {
		if familyOfVariant(catalog, option) == family.FamilyUID {
			return option, effort, nil
		}
	}
	return "", "", fmt.Errorf("MODEL_UNAVAILABLE: this Devin account may not use %q; it offers %v", model, options)
}

// findDevinFamily finds the family a family id, slug or variant uid names,
// and for a variant the effort its id adds to the family's.
func findDevinFamily(catalog []devinModelFamily, model string) (devinModelFamily, string, bool) {
	for _, family := range catalog {
		if family.FamilyUID == model || family.Slug == model {
			return family, "", true
		}
		for _, variant := range family.Variants {
			if variant.ModelUID == model {
				return family, strings.TrimPrefix(strings.TrimPrefix(model, variantBase(family)), "-"), true
			}
		}
	}
	return devinModelFamily{}, "", false
}

// variantBase is the id every variant of a family starts with: the family
// uid as variant ids spell it, which is not always the family uid itself
// (family claude-opus-4.7 has variants claude-opus-4-7-medium, …).
func variantBase(family devinModelFamily) string {
	if len(family.Variants) == 0 {
		return family.FamilyUID
	}
	base := family.Variants[0].ModelUID
	for _, variant := range family.Variants[1:] {
		for !strings.HasPrefix(variant.ModelUID, base) {
			base = base[:len(base)-1]
		}
	}
	// A shared prefix that ends inside a word (x-high, x-hyper share "x-h")
	// is cut back to the last whole word, unless a variant is that id itself.
	if !strings.HasSuffix(base, "-") && !familyHasVariant(family, base) {
		base = base[:strings.LastIndex(base, "-")+1]
	}
	return strings.TrimSuffix(base, "-")
}

func familyHasVariant(family devinModelFamily, uid string) bool {
	for _, variant := range family.Variants {
		if variant.ModelUID == uid {
			return true
		}
	}
	return false
}

func catalogFamilies(catalog []devinModelFamily) []string {
	names := make([]string, 0, len(catalog))
	for _, family := range catalog {
		names = append(names, family.FamilyUID)
	}
	sort.Strings(names)
	return names
}

// familyOfVariant is the bridge-facing model id of a variant.
func familyOfVariant(catalog []devinModelFamily, uid string) string {
	for _, family := range catalog {
		for _, variant := range family.Variants {
			if variant.ModelUID == uid {
				return family.FamilyUID
			}
		}
	}
	return uid
}
