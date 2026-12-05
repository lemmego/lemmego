package cmder

import "testing"

type testPrompter struct{}

func (testPrompter) Ask(string, ValidateFunc) Prompter { return testPrompter{} }
func (testPrompter) Confirm(string, rune) Prompter     { return testPrompter{} }
func (testPrompter) AskRepeat(string, ValidateFunc, ...func(any) Prompter) Prompter {
	return testPrompter{}
}
func (testPrompter) Select(string, []string) Prompter                      { return testPrompter{} }
func (testPrompter) MultiSelect(string, []*Item, int) Prompter             { return testPrompter{} }
func (testPrompter) When(func(any) bool, func(Prompter) Prompter) Prompter { return testPrompter{} }
func (testPrompter) Fill(any) Prompter                                     { return testPrompter{} }

func TestPromptResultFillAndConditionalChaining(t *testing.T) {
	result := &PromptResult{ShouldAskNext: true, Result: "Ada"}
	var value string
	if got := result.Fill(&value); got != result || value != "Ada" {
		t.Fatalf("Fill = %T, value %q", got, value)
	}
	funcs := []func() Prompter{
		func() Prompter { return result.Ask("name", nil) },
		func() Prompter { return result.Confirm("continue", 'y') },
		func() Prompter { return result.AskRepeat("more", nil) },
		func() Prompter { return result.Select("choice", nil) },
		func() Prompter { return result.MultiSelect("choices", nil, 0) },
	}
	for _, call := range funcs {
		if call() == nil {
			t.Fatal("conditional prompt did not return a prompter")
		}
	}
	called := false
	chained := result.When(func(v any) bool { return v == "Ada" }, func(Prompter) Prompter {
		called = true
		return testPrompter{}
	})
	if !called || chained == nil {
		t.Fatal("When did not run its matching prompt callback")
	}
}

func TestPromptResultStopsChainingWhenFinished(t *testing.T) {
	result := &PromptResult{ShouldAskNext: false, Result: "done"}
	if got := result.Fill("not a pointer"); got != result {
		t.Fatal("finished result should not inspect or modify Fill argument")
	}
	if result.Ask("", nil) != result || result.Confirm("", 'n') != result ||
		result.AskRepeat("", nil) != result || result.Select("", nil) != result ||
		result.MultiSelect("", nil, 0) != result {
		t.Fatal("finished result started another prompt")
	}
	called := false
	if result.When(func(any) bool { called = true; return true }, func(Prompter) Prompter { return testPrompter{} }) != result || called {
		t.Fatal("When callback ran after prompting was finished")
	}
	if result.When(func(any) bool { return false }, func(Prompter) Prompter { return testPrompter{} }) != result {
		t.Fatal("When did not preserve result when condition was false")
	}
}

func TestPromptResultFillRequiresPointerWhenActive(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Fill accepted a non-pointer while prompting continues")
		}
	}()
	(&PromptResult{ShouldAskNext: true, Result: "value"}).Fill("not a pointer")
}
