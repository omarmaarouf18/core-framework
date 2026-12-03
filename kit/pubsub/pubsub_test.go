package pubsub_test

import (
	"testing"

	"github.com/omarmaarouf18/weft/kit/pubsub"
	"github.com/omarmaarouf18/weft/kit/pubsub/pubsubtest"
)

func TestMemoryConformance(t *testing.T) {
	pubsubtest.Run(t, func(t *testing.T) (pubsub.PubSub, pubsub.PubSub) {
		m := pubsub.NewMemory(pubsub.MemoryOptions{})
		return m, m // one process: both "instances" share the broker
	})
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		p, ch string
		want  bool
	}{
		{"a", "a", true}, {"a", "ab", false}, {"a*", "ab", true}, {"a*", "a", true},
		{"*", "anything", true}, {"ws:*", "w", false},
	} {
		if got := pubsub.Match(c.p, c.ch); got != c.want {
			t.Errorf("Match(%q, %q) = %v", c.p, c.ch, got)
		}
	}
}
