package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	findingsDefaultLimit = 25
	findingsMaxLimit     = 100
)

// GetFindingsInput is get_findings' arguments.
type GetFindingsInput struct {
	Node           string `json:"node,omitempty" jsonschema:"Evaluate only this node's zone, exactly as list_nodes names it. Omit for every zone the collector holds"`
	Severity       string `json:"severity,omitempty" jsonschema:"Return only findings of this severity: warning (looks broken) or info (works, but guidance differs). Omit for both. Every rule this tool runs today reports at warning"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per finding its rule, severity, node, subject, summary and console link. detailed: adds the evidence each finding rests on, the remedy and the finding's key"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most findings to return. Default 25, at most 100"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Findings to skip, for the next page. Findings are ordered by zone, then by rule"`
}

// GetFindingsOutput is get_findings' answer.
type GetFindingsOutput struct {
	Total           int              `json:"total" jsonschema:"Findings from the rules that ran, after the severity filter and before paging. 0 means those rules found nothing in the zones they could read; it does not mean the cluster is clean (see coverage)"`
	Findings        []Finding        `json:"findings" jsonschema:"The findings, by zone then rule"`
	RulesRun        []RuleRun        `json:"rulesRun" jsonschema:"The rules evaluated for this answer, with how many zones each could judge. A rule with zonesSkipped did not look at those zones at all"`
	RulesNotCovered []RuleNotCovered `json:"rulesNotCovered" jsonschema:"Rules OVN Recon's console evaluates that this tool does not, by id, and why"`
	ZonesEvaluated  int              `json:"zonesEvaluated" jsonschema:"Zone snapshots the rules were given"`
	Warnings        []Warning        `json:"warnings,omitempty" jsonschema:"Warnings about the collection as a whole: a node named by ZONE_COLLECTION_FAILED has no snapshot and was not evaluated"`
	More            string           `json:"more,omitempty" jsonschema:"Present when findings were left out: how to get them"`
	Coverage        string           `json:"coverage" jsonschema:"What this answer covers and what it cannot see. Repeat it when reporting a quiet result"`
}

// Finding is one finding, under the rule id the console uses.
type Finding struct {
	RuleID      string            `json:"ruleId" jsonschema:"Stable rule id, the same one OVN Recon's console shows"`
	Severity    string            `json:"severity" jsonschema:"warning (looks broken: investigate) or info"`
	Node        string            `json:"node" jsonschema:"Node whose zone the finding is in"`
	Subject     FindingSubject    `json:"subject" jsonschema:"What the finding is about"`
	Summary     string            `json:"summary" jsonschema:"One sentence naming the object and what is wrong"`
	ConsoleLink string            `json:"consoleLink" jsonschema:"OVN Recon's page for the subject: the switch's page, or the node's logical topology for a finding on the zone. An absolute URL when the collector knows the console's address, else a path under the console URL"`
	Evidence    []FindingEvidence `json:"evidence,omitempty" jsonschema:"The facts the finding rests on and where each was read (detailed only)"`
	Remedy      *FindingRemedy    `json:"remedy,omitempty" jsonschema:"Where to look next (detailed only)"`
	Key         string            `json:"key,omitempty" jsonschema:"The finding's identity, equal to the console's for the same state (detailed only)"`
}

// FindingSubject is what a finding is about.
type FindingSubject struct {
	Kind string `json:"kind" jsonschema:"switch (a logical switch of the node's zone) or zone (the node's zone as a whole)"`
	Name string `json:"name" jsonschema:"The switch's name; for a zone, the node's name"`
}

// FindingEvidence is one fact a finding rests on.
type FindingEvidence struct {
	Fact   string `json:"fact" jsonschema:"The fact, in words"`
	Path   string `json:"path,omitempty" jsonschema:"The OVN table and column, or snapshot field, it was read from"`
	Origin string `json:"origin" jsonschema:"Where it was read: a node's northbound database, or the collector's snapshot"`
}

// FindingRemedy is where to look next.
type FindingRemedy struct {
	Text   string           `json:"text" jsonschema:"What to check, in words"`
	Verb   string           `json:"verb" jsonschema:"view: the target is where to look, not something to edit. OVN-Kubernetes owns the northbound rows"`
	Target KubernetesObject `json:"target" jsonschema:"The Kubernetes object to start from"`
}

// KubernetesObject names a Kubernetes object.
type KubernetesObject struct {
	APIVersion string `json:"apiVersion" jsonschema:"For example v1 or networking.k8s.io/v1"`
	Kind       string `json:"kind" jsonschema:"For example Node, NetworkPolicy, Namespace"`
	Namespace  string `json:"namespace,omitempty" jsonschema:"Absent for a cluster-scoped object"`
	Name       string `json:"name" jsonschema:"The object's name"`
}

// RuleRun is one rule's part in an answer.
type RuleRun struct {
	ID             string         `json:"id" jsonschema:"Rule id"`
	Severity       string         `json:"severity" jsonschema:"The severity its findings carry"`
	Title          string         `json:"title" jsonschema:"What the rule looks for"`
	ZonesEvaluated int            `json:"zonesEvaluated" jsonschema:"Zones the rule had the data to judge"`
	Findings       int            `json:"findings" jsonschema:"Findings it raised across those zones, before paging"`
	ZonesSkipped   []ZonesSkipped `json:"zonesSkipped,omitempty" jsonschema:"Zones the rule did not judge, grouped by reason. Absence of data is never a finding, so a rule stays quiet where it cannot read what it needs"`
}

// ZonesSkipped is the zones one rule did not judge, for one reason.
type ZonesSkipped struct {
	Reason string   `json:"reason" jsonschema:"Why the rule could not judge these zones"`
	Count  int      `json:"count" jsonschema:"How many zones"`
	Nodes  []string `json:"nodes" jsonschema:"Their nodes; the first 20 when there are more"`
}

// RuleNotCovered is a rule the console evaluates and this tool does not.
type RuleNotCovered struct {
	ID     string `json:"id" jsonschema:"Rule id as the console shows it"`
	Reason string `json:"reason" jsonschema:"Why it is not evaluated here"`
}

const getFindingsDescription = `Report what looks broken in the OVN logical network, as findings under the same rule ids OVN Recon's console shows. Each finding names its node, its subject (a logical switch, or the node's zone), one sentence of summary and a console link; ask for detailed to get the evidence and the remedy.

This tool runs three rules, the ones that need nothing but a zone's northbound snapshot:
- match-ref-unresolved: an ACL's match names a port group or address set that does not exist in the zone, so the ACL is likely not in force.
- mac-binding-orphan: a static MAC binding names a router port the zone does not hold. The collector does not collect that table yet, so today this rule can never fire; rulesRun says so.
- collector-degraded: the collector could not read a node's OVN and is serving a fallback or stale snapshot of it.

Reading the answer:
- An empty findings list is NOT a clean cluster. It means these three rules found nothing in the zones they could read. rulesRun says which zones each rule judged and which it skipped and why; rulesNotCovered and coverage say what was never looked at: every physical and Kubernetes rule (interfaces, bonds, bridge mappings, NNCE, MTU, masquerade subnet, Cluster Network Operator settings) and the logical rules lsp-down and mnp-missing-nad. Those are on the console's Findings page, linked in coverage.
- A collector-degraded finding on a node means every other answer about that node is not its live database.

Arguments: node narrows to one zone (names from list_nodes); severity filters (warning or info). Read-only.`

func registerGetFindings(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_findings",
		Title:       "Get findings for the logical network",
		Description: getFindingsDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input GetFindingsInput) (*sdk.CallToolResult, GetFindingsOutput, error) {
		output, err := getFindings(ctx, d, input)
		return nil, output, err
	})
}

func getFindings(ctx context.Context, d deps, input GetFindingsInput) (GetFindingsOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return GetFindingsOutput{}, err
	}
	severity := strings.ToLower(strings.TrimSpace(input.Severity))
	if severity != "" && severity != severityWarning && severity != severityInfo {
		return GetFindingsOutput{}, fmt.Errorf("severity %q is not valid. Use %q or %q, or omit it for both", input.Severity, severityWarning, severityInfo)
	}

	zones, collectionWarnings, err := findingsZones(ctx, d, input.Node)
	if err != nil {
		return GetFindingsOutput{}, err
	}

	output := GetFindingsOutput{
		Findings:        []Finding{},
		RulesRun:        []RuleRun{},
		RulesNotCovered: []RuleNotCovered{},
		ZonesEvaluated:  len(zones),
		Warnings:        warningsOf(collectionWarnings),
	}
	for _, rule := range rulesNotInGo {
		output.RulesNotCovered = append(output.RulesNotCovered, RuleNotCovered{ID: rule.ID, Reason: rule.Reason})
	}

	// Rules in the outer loop would order findings by rule; the answer is by
	// zone, so count per rule on the way.
	rules := []logicalRule{}
	for _, rule := range goLogicalRules {
		if severity == "" || rule.Severity == severity {
			rules = append(rules, rule)
		}
	}
	runs := make([]RuleRun, len(rules))
	skipped := make([]map[string][]string, len(rules))
	reasons := make([][]string, len(rules))
	for index, rule := range rules {
		runs[index] = RuleRun{ID: rule.ID, Severity: rule.Severity, Title: rule.Title}
		skipped[index] = map[string][]string{}
	}
	all := []ruleFinding{}
	for _, zone := range zones {
		for index, rule := range rules {
			if reason := rule.quiet(zone); reason != "" {
				if _, seen := skipped[index][reason]; !seen {
					reasons[index] = append(reasons[index], reason)
				}
				skipped[index][reason] = append(skipped[index][reason], zone.Node)
				continue
			}
			found := rule.evaluate(zone)
			runs[index].ZonesEvaluated++
			runs[index].Findings += len(found)
			all = append(all, found...)
		}
	}
	for index := range runs {
		for _, reason := range reasons[index] {
			nodes := skipped[index][reason]
			runs[index].ZonesSkipped = append(runs[index].ZonesSkipped, ZonesSkipped{
				Reason: reason, Count: len(nodes), Nodes: nodes[:min(len(nodes), namesInAnError)],
			})
		}
	}
	output.RulesRun = runs

	window, err := paginate(len(all), input.Limit, input.Offset, findingsDefaultLimit, findingsMaxLimit)
	if err != nil {
		return GetFindingsOutput{}, err
	}
	output.Total = window.total
	narrow := "pass node to read one zone's findings"
	if input.Node != "" {
		narrow = ""
	}
	output.More = window.more("findings", narrow)
	for _, found := range all[window.start:window.end] {
		output.Findings = append(output.Findings, findingOf(found, detailed, d.links))
	}
	output.Coverage = findingsCoverage(rules, severity, d.links)
	return output, nil
}

// findingsZones is the zones to evaluate: one node's, or every zone the
// collector holds, with the warnings about zones it could not collect.
func findingsZones(ctx context.Context, d deps, node string) ([]ruleZone, []snapshot.Warning, error) {
	if strings.TrimSpace(node) != "" {
		payload, err := resolveSnapshot(ctx, d.source, node)
		if err != nil {
			return nil, nil, err
		}
		return []ruleZone{{Node: payload.Metadata.NodeName, Snapshot: payload}}, nil, nil
	}
	status, snapshots, err := d.source.Status(ctx)
	if errors.Is(err, ErrNodesUnknown) {
		return nil, nil, errors.New("the collector has no list of nodes, so it cannot evaluate every zone. Pass node to evaluate one zone")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("the collector could not read the cluster's zones (%v). This is usually brief; retry in a few seconds, or pass node to evaluate one zone", err)
	}
	zones := make([]ruleZone, 0, len(snapshots))
	for index, payload := range snapshots {
		name := payload.Metadata.NodeName
		if name == "" && index < len(status.Zones) {
			name = status.Zones[index].NodeName
		}
		zones = append(zones, ruleZone{Node: name, Snapshot: payload})
	}
	return zones, status.Warnings, nil
}

func findingOf(found ruleFinding, detailed bool, links linker) Finding {
	out := Finding{
		RuleID:      found.RuleID,
		Severity:    found.Severity,
		Node:        found.Node,
		Subject:     FindingSubject{Kind: found.Subject.Kind, Name: found.Subject.Name},
		Summary:     found.Summary,
		ConsoleLink: links.nodeLogical(found.Node),
	}
	if found.Subject.Kind == subjectSwitch {
		out.ConsoleLink = links.construct(found.Node, constructKindSwitch, found.Subject.Name)
	}
	if !detailed {
		return out
	}
	out.Key = found.Key
	for _, evidence := range found.Evidence {
		out.Evidence = append(out.Evidence, FindingEvidence{Fact: evidence.Fact, Path: evidence.Path, Origin: evidence.Origin})
	}
	apiVersion := found.Remedy.Target.Version
	if found.Remedy.Target.Group != "" {
		apiVersion = found.Remedy.Target.Group + "/" + apiVersion
	}
	out.Remedy = &FindingRemedy{
		Text: found.Remedy.Text,
		Verb: found.Remedy.Verb,
		Target: KubernetesObject{
			APIVersion: apiVersion,
			Kind:       found.Remedy.Target.Kind,
			Namespace:  found.Remedy.Target.Namespace,
			Name:       found.Remedy.Target.Name,
		},
	}
	return out
}

func findingsCoverage(rules []logicalRule, severity string, links linker) string {
	ids := make([]string, 0, len(rules))
	for _, rule := range rules {
		ids = append(ids, rule.ID)
	}
	ran := "Rules run: " + strings.Join(ids, ", ") + "."
	if len(ids) == 0 {
		ran = fmt.Sprintf("No rule ran: none of the rules this tool has reports at severity %q.", severity)
	}
	notCovered := make([]string, 0, len(rulesNotInGo))
	for _, rule := range rulesNotInGo {
		notCovered = append(notCovered, rule.ID)
	}
	return ran + " These read OVN northbound snapshots only. Not covered here: the logical rules " + strings.Join(notCovered, " and ") +
		", and every physical and Kubernetes rule (interfaces, bonds, bridge mappings, NNCE, MTU, masquerade subnet, Cluster Network Operator settings). " +
		"A quiet answer is therefore not a clean cluster; the console's Findings page evaluates all of them: " + links.clusterFindings()
}
