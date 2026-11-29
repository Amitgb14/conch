package adapter

import "testing"

// What a switch carries back of an agent's own flags: the model and the
// effort it was started with, never a session or anything else.
func TestModelArgs(t *testing.T) {
	for in, want := range map[string]string{
		"--model haiku":                       "--model haiku",
		"--model=opus --resume abc --verbose": "--model=opus",
		"-m gpt-5 -c model_reasoning_effort=high -c sandbox_mode=x": "-m gpt-5 -c model_reasoning_effort=high",
		"--effort low --session-id 1234":                            "--effort low",
		"-c model=o4":                                               "-c model=o4",
		"resume abc":                                                "",
		"":                                                          "",
		"--model":                                                   "",
	} {
		if got := ModelArgs(in); got != want {
			t.Errorf("ModelArgs(%q) = %q, want %q", in, got, want)
		}
	}
}
