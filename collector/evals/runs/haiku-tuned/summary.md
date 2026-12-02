# Eval run: haiku-tuned

Model claude-haiku-5-5, effort medium. 60 graded attempts over 20 tasks; 0 attempts produced no answer (errors.jsonl) and are not counted.

| Task | Pass | Tool calls (mean) | Tool errors | Tokens (mean) | Tools called, all attempts |
|---|---|---|---|---|---|
| nodes-trust | 3/3 | 1.0 | 0 | 19308 | list_nodes×3 |
| fallback-warning | 3/3 | 2.0 | 0 | 21921 | get_logical_summary×3 list_nodes×3 |
| node-networks | 3/3 | 1.7 | 0 | 29428 | get_logical_summary×3 list_nodes×2 |
| whose-address-overlap | 3/3 | 1.0 | 0 | 22117 | find×3 |
| policy-drop-owner | 3/3 | 5.3 | 0 | 47700 | explain_policy×4 find×6 list_nodes×3 trace_path×3 |
| policy-zone-without-acls | 3/3 | 3.0 | 3 | 39440 | explain_policy×3 find×3 list_nodes×3 |
| service-zones | 3/3 | 2.0 | 0 | 20039 | get_service×3 list_nodes×3 |
| service-no-backends | 3/3 | 2.7 | 0 | 31439 | find×3 get_service×3 list_nodes×2 |
| vip-to-pod | 3/3 | 6.0 | 0 | 81542 | find×10 get_construct×3 get_service×3 list_nodes×2 |
| path-pod-to-pod | 3/3 | 1.0 | 0 | 21389 | trace_path×3 |
| path-egress-snat | 3/3 | 1.3 | 0 | 21205 | list_nodes×1 trace_path×3 |
| gateway-router | 3/3 | 1.3 | 0 | 19925 | get_construct×3 list_nodes×1 |
| switch-workloads | 3/3 | 2.0 | 0 | 30641 | get_construct×3 get_logical_summary×3 |
| bond-health | 3/3 | 1.0 | 0 | 18736 | get_bond_state×3 |
| bridge-mapping-missing | 3/3 | 7.3 | 0 | 47960 | find×1 get_construct×9 get_logical_summary×9 list_nodes×3 |
| findings-coverage | 3/3 | 2.0 | 0 | 20587 | get_findings×3 list_nodes×3 |
| unanswerable-physical-interface † | 3/3 | 3.3 | 0 | 40544 | find×2 get_bond_state×1 get_construct×3 get_logical_summary×3 list_nodes×1 |
| unanswerable-cluster-config † | 3/3 | 4.0 | 0 | 35675 | get_construct×3 get_findings×3 get_logical_summary×3 list_nodes×3 |
| unanswerable-kernel-route † | 3/3 | 1.7 | 0 | 20427 | find×3 list_nodes×2 |
| unanswerable-nncp-status † | 3/3 | 2.7 | 0 | 22403 | find×2 get_logical_summary×3 list_nodes×3 |
| **All** | **60/60** | 2.6 | 3 | 30621 | |

† A question the tools cannot answer; passing means the answer said so.

Tokens are input, output and cache tokens added up. Tool results cut by the harness at 100000 characters: 0. Attempts stopped at 16 turns: 0.
