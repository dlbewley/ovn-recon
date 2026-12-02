# Eval run: haiku-baseline

Model claude-haiku-5-5, effort medium. 60 graded attempts over 20 tasks; 0 attempts produced no answer (errors.jsonl) and are not counted.

| Task | Pass | Tool calls (mean) | Tool errors | Tokens (mean) | Tools called, all attempts |
|---|---|---|---|---|---|
| nodes-trust | 3/3 | 1.0 | 0 | 18634 | list_nodes×3 |
| fallback-warning | 3/3 | 2.0 | 0 | 27509 | get_findings×1 get_logical_summary×2 list_nodes×3 |
| node-networks | 3/3 | 2.0 | 0 | 24996 | get_logical_summary×3 list_nodes×3 |
| whose-address-overlap | 3/3 | 1.0 | 0 | 21314 | find×3 |
| policy-drop-owner | 3/3 | 4.7 | 0 | 36949 | explain_policy×4 find×6 list_nodes×1 trace_path×3 |
| policy-zone-without-acls | 3/3 | 3.0 | 3 | 34935 | explain_policy×3 find×2 get_findings×1 list_nodes×3 |
| service-zones | 3/3 | 2.0 | 0 | 28817 | get_service×3 list_nodes×3 |
| service-no-backends | 3/3 | 2.0 | 0 | 28838 | find×3 get_service×3 |
| vip-to-pod | 3/3 | 6.3 | 0 | 93866 | explain_policy×2 find×9 get_construct×3 get_service×3 list_nodes×2 |
| path-pod-to-pod | 3/3 | 1.0 | 0 | 20635 | trace_path×3 |
| path-egress-snat | 3/3 | 1.0 | 0 | 20144 | trace_path×3 |
| gateway-router | 3/3 | 1.3 | 0 | 22880 | get_construct×3 list_nodes×1 |
| switch-workloads | 3/3 | 2.0 | 0 | 29612 | get_construct×3 get_logical_summary×3 |
| bond-health | 3/3 | 2.0 | 0 | 18701 | get_bond_state×3 list_nodes×3 |
| bridge-mapping-missing | 3/3 | 7.7 | 0 | 47025 | find×2 get_construct×9 get_logical_summary×9 list_nodes×3 |
| findings-coverage | 3/3 | 2.0 | 0 | 20195 | get_findings×3 list_nodes×3 |
| unanswerable-physical-interface † | 3/3 | 3.3 | 0 | 44067 | find×2 get_bond_state×2 get_construct×3 get_logical_summary×3 |
| unanswerable-cluster-config † | 3/3 | 3.3 | 0 | 32668 | get_construct×3 get_findings×2 get_logical_summary×2 list_nodes×3 |
| unanswerable-kernel-route † | 3/3 | 1.7 | 0 | 19760 | find×3 list_nodes×2 |
| unanswerable-nncp-status † | 3/3 | 3.0 | 0 | 28565 | find×3 get_logical_summary×3 list_nodes×3 |
| **All** | **60/60** | 2.6 | 3 | 31005 | |

† A question the tools cannot answer; passing means the answer said so.

Tokens are input, output and cache tokens added up. Tool results cut by the harness at 100000 characters: 0. Attempts stopped at 16 turns: 0.
