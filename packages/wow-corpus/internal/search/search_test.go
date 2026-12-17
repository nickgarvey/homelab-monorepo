package search

import (
	"testing"

	"homelab/wow-corpus/internal/docs"
)

func TestTopicOf(t *testing.T) {
	cases := []struct {
		d     docs.Doc
		topic string
		num   int32
	}{
		{docs.Doc{Source: "forums-us", Key: "forums-us:post:1", URL: "https://us.forums.blizzard.com/en/wow/t/hunters-need-to-be-tuned/2432894/151"}, "forums-us:topic:2432894", 151},
		{docs.Doc{Source: "forums-us", Key: "forums-us:post:2", URL: "https://us.forums.blizzard.com/en/wow/t/x/2432894/1/"}, "forums-us:topic:2432894", 1},
		{docs.Doc{Source: "tavern", Key: "tavern:/forever/guides/x/", URL: "https://www.warcrafttavern.com/forever/guides/x/"}, "tavern:/forever/guides/x/", 0},
	}
	for _, c := range cases {
		topic, num := topicOf(c.d)
		if topic != c.topic {
			t.Errorf("%s: topic %q, want %q", c.d.URL, topic, c.topic)
		}
		if (num == nil) != (c.num == 0) || (num != nil && *num != c.num) {
			t.Errorf("%s: post number %v, want %d", c.d.URL, num, c.num)
		}
	}
}
