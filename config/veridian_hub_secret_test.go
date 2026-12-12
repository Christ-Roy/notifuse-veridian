package config

import "testing"

func TestVeridianHubAPISecret(t *testing.T) {
	if got := veridianHubAPISecret("neuf", "ancien"); got != "neuf" {
		t.Fatalf("le courant de la tâche doit l'emporter : %q", got)
	}
	if got := veridianHubAPISecret("", "ancien"); got != "ancien" {
		t.Fatalf("sans courant, le secret du job : %q", got)
	}
}
