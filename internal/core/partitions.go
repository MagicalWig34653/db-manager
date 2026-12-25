// SPDX-License-Identifier: AGPL-3.0-only
package core

import (
	"context"
	"github.com/MagicalWig34653/db-manager/internal/dbplan"
)

const PartitionsContractVersion = "0.22.0"
const PrefixMaxTables = 100

// PartitionDefinition accepts typed bounds, never SQL expressions. Values are
// signed decimal integers, quoted text, or the explicit range sentinels.
type PartitionDefinition struct {
	Name      string   `json:"name"`
	LessThan  *string  `json:"less_than,omitempty"`
	From      *string  `json:"from,omitempty"`
	To        *string  `json:"to,omitempty"`
	Values    []string `json:"values,omitempty"`
	Modulus   int      `json:"modulus,omitempty"`
	Remainder int      `json:"remainder,omitempty"`
}
type PartitionRequest struct {
	Connection  Connection            `json:"connection"`
	Table       TableRef              `json:"table"`
	Action      string                `json:"action,omitempty"`
	Method      string                `json:"method,omitempty"`
	Column      string                `json:"column,omitempty"`
	Partitions  []string              `json:"partitions,omitempty"`
	Definitions []PartitionDefinition `json:"definitions,omitempty"`
	Count       int                   `json:"count,omitempty"`
	TimeoutMS   int                   `json:"timeout_ms,omitempty"`
}
type PartitionInfo struct {
	Table         TableRef `json:"table"`
	Bound         string   `json:"bound"`
	EstimatedRows *int64   `json:"estimated_rows"`
}
type PartitionsResult struct {
	Driver     string          `json:"driver"`
	Table      TableRef        `json:"table"`
	Method     string          `json:"method"`
	Expression string          `json:"expression"`
	Partitions []PartitionInfo `json:"partitions"`
	Notes      []string        `json:"notes"`
}
type StructurePlan struct {
	dbplan.Plan
	Action       string               `json:"action"`
	Confirmation ObjectOpConfirmation `json:"confirmation"`
}
type StructureExecuteRequest struct {
	PartitionRequest
	Confirm            dbplan.Confirmation `json:"confirm"`
	ExpectedPlanSHA256 string              `json:"expected_plan_sha256"`
}
type PrefixRequest struct {
	Connection Connection `json:"connection"`
	Schema     string     `json:"schema,omitempty"`
	Prefix     string     `json:"prefix"`
	Action     string     `json:"action,omitempty"`
	NewPrefix  string     `json:"new_prefix,omitempty"`
	TimeoutMS  int        `json:"timeout_ms,omitempty"`
}
type PrefixResult struct {
	Tables []TableRef `json:"tables"`
}
type PrefixExecuteRequest struct {
	PrefixRequest
	Confirm            dbplan.Confirmation `json:"confirm"`
	ExpectedPlanSHA256 string              `json:"expected_plan_sha256"`
}

// PrefixTableResult reports the per-table state of a prefix batch. Status is
// "applied", "not_applied" or "unknown"; the batch is never reported as a
// whole when it could be partial.
type PrefixTableResult struct {
	Table              TableRef `json:"table"`
	Status             string   `json:"status"`
	StatementsTotal    int      `json:"statements_total"`
	StatementsExecuted int      `json:"statements_executed"`
}
type PrefixExecuteResult struct {
	ObjectOpResult
	Tables []PrefixTableResult `json:"tables"`
}
type PartitionsEngine interface {
	Partitions(context.Context, PartitionRequest) (PartitionsResult, error)
	PlanPartitions(context.Context, PartitionRequest) (StructurePlan, error)
	ExecutePartitions(context.Context, StructureExecuteRequest) (ObjectOpResult, error)
	PrefixTables(context.Context, PrefixRequest) (PrefixResult, error)
	PlanPrefix(context.Context, PrefixRequest) (StructurePlan, error)
	ExecutePrefix(context.Context, PrefixExecuteRequest) (PrefixExecuteResult, error)
}

func PartitionsCapabilities() dbplan.Capabilities {
	c := dbplan.Capabilities{}
	actions := []string{"inspect", "define", "add", "drop", "reorganize", "coalesce", "remove", "analyze", "check", "optimize", "rebuild", "repair", "truncate", "attach", "detach"}
	for _, a := range actions {
		c.Set("sqlite", a, dbplan.Capability{Support: dbplan.Unsupported, Reason: "SQLite unterstützt keine Partitionierung."})
		my := dbplan.Capability{Support: dbplan.Limited, Reason: "Ob das geht, hängt vom Server und der Tabellenart ab. Die Tabelle kann gesperrt sein, und die Änderung lässt sich nicht zurücknehmen. Aufgeteilt wird nach einer Spalte, ohne Unterpartitionen."}
		if a == "attach" || a == "detach" {
			my = dbplan.Capability{Support: dbplan.Unsupported, Reason: "Anhängen und Abtrennen gibt es nur bei PostgreSQL-Partitionen."}
		}
		c.Set("mysql", a, my)
		pg := dbplan.Capability{Support: dbplan.Unsupported, Reason: "PostgreSQL kann eine bestehende Tabelle nicht nachträglich aufteilen."}
		switch a {
		case "inspect", "add", "attach", "detach", "drop", "truncate", "analyze":
			pg = dbplan.Capability{Support: dbplan.Limited, Reason: "Nur bei Tabellen, die schon aufgeteilt angelegt wurden. Eine neue Partition wird als eigene Tabelle angelegt, und Analysieren läuft je Partition."}
		}
		c.Set("postgres", a, pg)
	}
	return c
}
