# Eval run: tuned

Model claude-opus-5-5, effort medium. 60 graded attempts over 20 tasks; 0 attempts produced no answer (errors.jsonl) and are not counted.

| Task | Pass | Tool calls (mean) | Tool errors | Tokens (mean) | Tools called, all attempts |
|---|---|---|---|---|---|
| nodes-trust | 3/3 | 1.0 | 0 | 19141 | list_nodes×3 |
| fallback-warning | 3/3 | 2.0 | 0 | 20502 | get_findings×3 list_nodes×3 |
| node-networks | 3/3 | 1.0 | 0 | 21079 | get_logical_summary×3 |
| whose-address-overlap | 3/3 | 2.0 | 0 | 23236 | find×3 list_nodes×3 |
| policy-drop-owner | 3/3 | 4.0 | 0 | 32761 | explain_policy×6 find×6 |
| policy-zone-without-acls | 3/3 | 2.0 | 3 | 28484 | explain_policy×3 list_nodes×3 |
| service-zones | 3/3 | 2.0 | 0 | 19895 | get_service×3 list_nodes×3 |
| service-no-backends | 3/3 | 2.0 | 0 | 19969 | get_service×3 list_nodes×3 |
| vip-to-pod | 3/3 | 3.7 | 0 | 40147 | find×5 get_service×3 list_nodes×3 |
| path-pod-to-pod | 3/3 | 2.0 | 0 | 22233 | list_nodes×3 trace_path×3 |
| path-egress-snat | 3/3 | 1.3 | 0 | 25009 | list_nodes×1 trace_path×3 |
| gateway-router | 3/3 | 1.0 | 0 | 19217 | get_construct×3 |
| switch-workloads | 3/3 | 2.0 | 0 | 29662 | get_construct×3 get_logical_summary×3 |
| bond-health | 3/3 | 1.0 | 0 | 18755 | get_bond_state×3 |
| bridge-mapping-missing | 3/3 | 5.3 | 0 | 44337 | get_construct×4 get_logical_summary×9 list_nodes×3 |
| findings-coverage | 3/3 | 2.0 | 0 | 20268 | get_findings×3 list_nodes×3 |
| unanswerable-physical-interface † | 3/3 | 3.3 | 0 | 47075 | find×1 get_bond_state×3 get_construct×3 get_logical_summary×3 |
| unanswerable-cluster-config † | 3/3 | 1.3 | 0 | 23109 | get_construct×1 get_findings×2 list_nodes×1 |
| unanswerable-kernel-route † | 3/3 | 1.0 | 0 | 19336 | find×3 |
| unanswerable-nncp-status † | 3/3 | 1.3 | 0 | 21363 | get_bond_state×1 get_logical_summary×3 |
| **All** | **60/60** | 2.1 | 3 | 25779 | |

† A question the tools cannot answer; passing means the answer said so.

Tokens are input, output and cache tokens added up. Tool results cut by the harness at 100000 characters: 0. Attempts stopped at 16 turns: 0.
