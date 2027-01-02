package spawn

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// agentNameMax bounds an agent's name. The metas on disk hold names made with
// it.
const agentNameMax = 32

var (
	agentPrefixShape = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	agentIDShape     = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]*[a-z0-9])?$`)
)

// agentName is `<prefix>-<raw>` for an id that is short and plain, and
// `<prefix>--<hash>` for every other. The captain and the logs call the agent
// by it; nothing is looked up by it, so two ids whose short hashes agree do no
// harm.
func agentName(prefix, raw string) (string, error) {
	if !agentPrefixShape.MatchString(prefix) || len(prefix) > agentNameMax-10 {
		return "", fmt.Errorf("invalid agent name prefix %q", prefix)
	}
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("empty agent name")
	}
	if name := prefix + "-" + raw; len(name) <= agentNameMax && agentIDShape.MatchString(raw) {
		return name, nil
	}
	sum := sha256.Sum256([]byte(prefix + "\x00" + raw))
	return prefix + "--" + hex.EncodeToString(sum[:])[:agentNameMax-len(prefix)-2], nil
}
