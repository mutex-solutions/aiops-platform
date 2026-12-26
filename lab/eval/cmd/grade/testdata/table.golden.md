Smoke baseline, reading 2027-01-sample. It shows no difference below roughly 20 points.

Case set 366752e2feeb0e5913ff815e10713119b14039e5b957088415f691988d3f3937, grader 2, product a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1 (sha256:b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2).

An answer that reads nothing and names what alerts is right in 2 of the 3 cases (67 %).

| Arm | Rate | right | wrong | unresolved | unread | no-answer | no-alert | skipped | void | Right where that is not the answer | void by a leak | Wrong with no doubt signal | Not right after a missed read |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| default | 3 of 9 (33 %) | 3 | 4 | 0 | 2 | 0 | 0 | 0 | 0 | 1 of 3 (33 %) | 0 | 2 of 4 (50 %) | 2 of 6 (33 %) |
| open | 0 of 3 (0 %) | 0 | 0 | 3 | 0 | 0 | 3 | 3 | 1 | none | 1 | none | 3 of 3 (100 %) |

- default: example-publisher/example-27b at c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3, Apache-2.0, quantisation none, on example-server 1.0.0; harness aiops/harness-native 0.1.0.
- open: another-publisher/example-31b at d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4, MIT, quantisation w4a16, on example-server 1.0.0; harness aiops/harness-native 0.1.0.
