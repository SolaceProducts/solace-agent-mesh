// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volumeslot

import (
	"fmt"
	"time"
)

const (
	ProvisionStatic     = "static"
	ProvisionAutoCreate = "auto_create"
	ProvisionPromptUser = "prompt_user"
)

const (
	FieldName      = "name"
	FieldProvision = "provision"
	FieldVolumeID  = "volume_id"
	FieldTTL       = "ttl"
	FieldLifetime  = "lifetime"
)

const LifetimeRun = "run"

type Slot struct {
	Name string

	Provision string

	VolumeID string

	TTL string

	Lifetime string

	Description string

	PromptMessage string

	AllowExec bool
}

type Problem struct {
	Index   int
	Slot    string
	Field   string
	Message string
}

func (p Problem) Error() string {
	if p.Slot == "" {
		return fmt.Sprintf("volume slot #%d: %s: %s", p.Index, p.Field, p.Message)
	}
	return fmt.Sprintf("volume slot %q: %s: %s", p.Slot, p.Field, p.Message)
}

func FromMap(m map[string]any) Slot {
	return Slot{
		Name:          stringField(m, FieldName),
		Provision:     stringField(m, FieldProvision),
		VolumeID:      stringField(m, FieldVolumeID),
		TTL:           stringField(m, FieldTTL),
		Lifetime:      stringField(m, FieldLifetime),
		Description:   stringField(m, "description"),
		PromptMessage: stringField(m, "prompt_message"),
		AllowExec:     boolField(m, "allow_exec"),
	}
}

func Parse(raw []any) ([]Slot, []Problem) {
	var slots []Slot
	var problems []Problem
	seen := make(map[string]bool, len(raw))
	for i, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		slot := FromMap(m)
		problems = append(problems, nameProblems(i, slot.Name, seen)...)
		problems = append(problems, provisionProblems(i, slot)...)
		problems = append(problems, lifetimeProblems(i, slot)...)
		slots = append(slots, slot)
	}
	return slots, problems
}

func nameProblems(index int, name string, seen map[string]bool) []Problem {
	if name == "" {
		return []Problem{{Index: index, Field: FieldName, Message: "required"}}
	}
	if seen[name] {
		return []Problem{{Index: index, Slot: name, Field: FieldName, Message: fmt.Sprintf("duplicate slot name %q", name)}}
	}
	seen[name] = true
	return nil
}

func provisionProblems(index int, slot Slot) []Problem {
	problem := func(field, message string) []Problem {
		return []Problem{{Index: index, Slot: slot.Name, Field: field, Message: message}}
	}
	switch slot.Provision {
	case ProvisionStatic:
		if slot.VolumeID == "" {
			return problem(FieldVolumeID, "required when provision is static")
		}
	case ProvisionAutoCreate:
		if slot.TTL == "" {
			return problem(FieldTTL, "required when provision is auto_create")
		}
		if _, err := time.ParseDuration(slot.TTL); err != nil {
			return problem(FieldTTL, fmt.Sprintf("%q is not a duration such as 24h or 30m", slot.TTL))
		}
	case ProvisionPromptUser:
	default:
		return problem(FieldProvision, fmt.Sprintf("unknown provision %q; use static, auto_create or prompt_user", slot.Provision))
	}
	return nil
}

func lifetimeProblems(index int, slot Slot) []Problem {
	problem := func(message string) []Problem {
		return []Problem{{Index: index, Slot: slot.Name, Field: FieldLifetime, Message: message}}
	}
	switch {
	case slot.Lifetime == "":
		return nil
	case slot.Lifetime != LifetimeRun:
		return problem(fmt.Sprintf("unknown lifetime %q; use run or leave it out", slot.Lifetime))
	case slot.Provision != ProvisionAutoCreate:
		return problem(fmt.Sprintf("run needs provision auto_create, not %q", slot.Provision))
	}
	return nil
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func boolField(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}
