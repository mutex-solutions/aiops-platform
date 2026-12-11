package main

// The Python output of the adapter generator and its half of the parity check (ADR-048
// decision 31; ADR-063 decisions 13, 30 and 45; G4-D7 to G4-D10), which stand in until
// they are written (lane G4 of group 4).

import "google.golang.org/protobuf/types/descriptorpb"

// pythonFiles returns the Python files that the generator writes for the descriptor set,
// each by its slash path in root, from compiled, the compiler's Python output by its path
// under the compiler's --python_out directory: the compiler's message modules, kept byte
// for byte at their mapped paths, the glue of the protocol, and one module per
// definition and major.
//
// It stands in until it is written: it writes nothing, and the cases of python_test.go
// expect the files.
func pythonFiles(root string, set *descriptorpb.FileDescriptorSet, compiled map[string][]byte) (map[string][]byte, error) {
	return map[string][]byte{}, nil
}
