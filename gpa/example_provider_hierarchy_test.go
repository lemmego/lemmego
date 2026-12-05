package gpa

import "testing"

// Keep the package-level usage examples executable so changes to the public
// provider interfaces cannot leave their documentation silently stale.
func TestProviderHierarchyExamplesRun(t *testing.T) {
	ExampleProviderUsage()
	RealWorldExample()
}
