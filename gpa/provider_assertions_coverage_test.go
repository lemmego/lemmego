package gpa

import "testing"

type assertionBase struct{}

func (assertionBase) Configure(Config) error       { return nil }
func (assertionBase) Health() error                { return nil }
func (assertionBase) Close() error                 { return nil }
func (assertionBase) SupportedFeatures() []Feature { return nil }
func (assertionBase) ProviderInfo() ProviderInfo   { return ProviderInfo{} }

type allCapabilities struct {
	assertionBase
	SQLProvider
	KeyValueProvider
	DocumentProvider
}

func (p allCapabilities) Configure(c Config) error     { return p.assertionBase.Configure(c) }
func (p allCapabilities) Health() error                { return p.assertionBase.Health() }
func (p allCapabilities) Close() error                 { return p.assertionBase.Close() }
func (p allCapabilities) SupportedFeatures() []Feature { return p.assertionBase.SupportedFeatures() }
func (p allCapabilities) ProviderInfo() ProviderInfo   { return p.assertionBase.ProviderInfo() }

type wideCapability struct {
	assertionBase
	WideColumnProvider
}

func (p wideCapability) Configure(c Config) error     { return p.assertionBase.Configure(c) }
func (p wideCapability) Health() error                { return p.assertionBase.Health() }
func (p wideCapability) Close() error                 { return p.assertionBase.Close() }
func (p wideCapability) SupportedFeatures() []Feature { return p.assertionBase.SupportedFeatures() }
func (p wideCapability) ProviderInfo() ProviderInfo   { return p.assertionBase.ProviderInfo() }

type graphCapability struct {
	assertionBase
	GraphProvider
}

func (p graphCapability) Configure(c Config) error     { return p.assertionBase.Configure(c) }
func (p graphCapability) Health() error                { return p.assertionBase.Health() }
func (p graphCapability) Close() error                 { return p.assertionBase.Close() }
func (p graphCapability) SupportedFeatures() []Feature { return p.assertionBase.SupportedFeatures() }
func (p graphCapability) ProviderInfo() ProviderInfo   { return p.assertionBase.ProviderInfo() }

func TestProviderAssertionHelpersCoverSupportedAndUnsupportedTypes(t *testing.T) {
	base := Provider(assertionBase{})
	if _, ok := AsSQLProvider(base); ok || IsSQLProvider(base) {
		t.Fatal("base provider unexpectedly satisfies SQLProvider")
	}
	if _, ok := AsKeyValueProvider(base); ok || IsKeyValueProvider(base) {
		t.Fatal("base provider unexpectedly satisfies KeyValueProvider")
	}
	if _, ok := AsDocumentProvider(base); ok || IsDocumentProvider(base) {
		t.Fatal("base provider unexpectedly satisfies DocumentProvider")
	}
	if _, ok := AsWideColumnProvider(base); ok || IsWideColumnProvider(base) {
		t.Fatal("base provider unexpectedly satisfies WideColumnProvider")
	}
	if _, ok := AsGraphProvider(base); ok || IsGraphProvider(base) {
		t.Fatal("base provider unexpectedly satisfies GraphProvider")
	}

	capable := Provider(allCapabilities{assertionBase: assertionBase{}})
	providers := []struct {
		name  string
		check func(Provider) bool
	}{
		{"sql", IsSQLProvider},
		{"key value", IsKeyValueProvider},
		{"document", IsDocumentProvider},
		{"wide column", IsWideColumnProvider},
		{"graph", IsGraphProvider},
	}
	for _, tc := range providers {
		t.Run(tc.name, func(t *testing.T) {
			provider := capable
			if tc.name == "wide column" {
				provider = wideCapability{assertionBase: assertionBase{}}
			} else if tc.name == "graph" {
				provider = graphCapability{assertionBase: assertionBase{}}
			}
			if !tc.check(provider) {
				t.Fatalf("provider %T did not satisfy its capability", provider)
			}
		})
	}
	if _, ok := AsSQLProvider(capable); !ok {
		t.Fatal("AsSQLProvider rejected an SQLProvider")
	}
	if _, ok := AsKeyValueProvider(capable); !ok {
		t.Fatal("AsKeyValueProvider rejected a KeyValueProvider")
	}
	if _, ok := AsDocumentProvider(capable); !ok {
		t.Fatal("AsDocumentProvider rejected a DocumentProvider")
	}
	if _, ok := AsWideColumnProvider(Provider(wideCapability{assertionBase: assertionBase{}})); !ok {
		t.Fatal("AsWideColumnProvider rejected a WideColumnProvider")
	}
	if _, ok := AsGraphProvider(Provider(graphCapability{assertionBase: assertionBase{}})); !ok {
		t.Fatal("AsGraphProvider rejected a GraphProvider")
	}
}
