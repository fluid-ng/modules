package web

import "testing"

// A stopped access says what it held: an MCP secret, or an application password.
func TestDeadCauseFollowsWhatTheAccessHeld(t *testing.T) {
	for _, c := range []struct {
		dead   string
		secret bool
		want   string
	}{
		{deadRefused, false, "le serveur de messagerie a refusé son mot de passe d’application ou votre compte"},
		{deadRefused, true, "le serveur de messagerie a refusé son secret MCP ou votre compte"},
		{deadOtherAccount, false, "son mot de passe d’application ouvrait un autre compte que le vôtre"},
		{deadOtherAccount, true, "son secret MCP ouvrait un autre compte que le vôtre"},
		{deadBeforeActivation, true, "il ne fait pas partie de l’activation en cours du MCP sur votre compte"},
		{"autre", true, "le serveur de messagerie l’a refusé"},
	} {
		if got := deadCause(french, c.dead, c.secret); got != c.want {
			t.Errorf("deadCause(%q, %v) = %q, want %q", c.dead, c.secret, got, c.want)
		}
	}
}
