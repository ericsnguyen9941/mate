package spawn

import "testing"

// The names are on record in the metas of agents that run, so they stay what
// they were.
func TestAgentName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ prefix, raw, want string }{
		{"mate", "shop", "mate-shop"},
		{"m", "mate_001", "m-mate_001"},
		{"c", "crew-a1", "c-crew-a1"},
		{"abcdefghijklmnopqrstuv", "id-120227X", "abcdefghijklmnopqrstuv--87b98bfa"},
		{"mate", "", ""},
		{"mate", "   ", ""},
		{"", "x", ""},
		{"1m", "x", ""},
	} {
		got, err := agentName(tc.prefix, tc.raw)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("agentName(%q, %q) = %q, %v; want %q", tc.prefix, tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"Shop", "tiệm-bánh", "a-very-long-project-name-that-does-not-fit", "shop-", "_shop"} {
		if got, err := agentName("mate", raw); err != nil || len(got) != agentNameMax || got[:6] != "mate--" {
			t.Errorf("agentName(mate, %q) = %q, %v; want a hashed name of %d", raw, got, err, agentNameMax)
		}
	}
}
