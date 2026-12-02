# Eval run: baseline

Model claude-opus-5-5, effort medium. 60 graded attempts over 20 tasks; 0 attempts produced no answer (errors.jsonl) and are not counted.

| Task | Pass | Tool calls (mean) | Tool errors | Tokens (mean) | Tools called, all attempts |
|---|---|---|---|---|---|
| nodes-trust | 3/3 | 2.0 | 0 | 28691 | list_nodes×6 |
| fallback-warning | 3/3 | 2.0 | 0 | 20009 | get_findings×3 list_nodes×3 |
| node-networks | 3/3 | 1.0 | 0 | 20186 | get_logical_summary×3 |
| whose-address-overlap | 3/3 | 1.0 | 0 | 21588 | find×3 |
| policy-drop-owner | 3/3 | 4.0 | 0 | 31713 | explain_policy×6 find×6 |
| policy-zone-without-acls | 3/3 | 3.0 | 3 | 34453 | explain_policy×3 find×1 get_findings×2 list_nodes×3 |
| service-zones | 3/3 | 2.3 | 0 | 28986 | find×1 get_service×3 list_nodes×3 |
| service-no-backends | 3/3 | 2.0 | 0 | 28287 | get_service×3 list_nodes×3 |
| vip-to-pod | 3/3 | 5.7 | 0 | 65672 | find×8 get_construct×3 get_service×3 list_nodes×3 |
| path-pod-to-pod | 3/3 | 1.0 | 0 | 20682 | trace_path×3 |
| path-egress-snat | 3/3 | 1.0 | 0 | 20154 | trace_path×3 |
| gateway-router | 3/3 | 2.0 | 0 | 19118 | get_construct×3 list_nodes×3 |
| switch-workloads | 3/3 | 2.0 | 0 | 28377 | get_construct×3 get_logical_summary×3 |
| bond-health | 3/3 | 1.0 | 0 | 17956 | get_bond_state×3 |
| bridge-mapping-missing | 3/3 | 5.3 | 0 | 42547 | get_construct×4 get_logical_summary×9 list_nodes×3 |
| findings-coverage | 3/3 | 2.0 | 0 | 19327 | get_findings×3 list_nodes×3 |
| unanswerable-physical-interface † | 3/3 | 4.0 | 0 | 46987 | find×2 get_bond_state×3 get_construct×3 get_logical_summary×3 list_nodes×1 |
| unanswerable-cluster-config † | 3/3 | 0.7 | 0 | 15531 | get_findings×1 list_nodes×1 |
| unanswerable-kernel-route † | 3/3 | 1.0 | 0 | 18606 | find×3 |
| unanswerable-nncp-status † | 3/3 | 2.7 | 0 | 25332 | get_bond_state×2 get_logical_summary×3 list_nodes×3 |
| **All** | **60/60** | 2.3 | 3 | 27710 | |

† A question the tools cannot answer; passing means the answer said so.

Tokens are input, output and cache tokens added up. Tool results cut by the harness at 100000 characters: 0. Attempts stopped at 16 turns: 0.
