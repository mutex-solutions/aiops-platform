package main

// The Python name rule of the definition lint (ADR-048 decision 31; ADR-063 decision 13;
// G4-D10): a definition whose Python names break the rule fails, and so does the adapter
// generator that writes the module of the definition.

// pythonNames returns the problems of the Python names of the definition d (ADR-048
// decision 31; G4-D10), or nil.
//
// It stands in until it is written (lane G4 of group 4): it reads nothing, and
// python_test.go expects the problems of the names that the rule refuses.
func pythonNames(d *definition) []string { return nil }
