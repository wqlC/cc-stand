package dingtalkdws

import (
	"context"
	"encoding/json"
	"strings"

	platformapi "github.com/alibaba/cc-stand/platform"
)

// GroupBots returns only identities in the message sender/mention namespace.
// Neither openBotId nor robotCode can substitute for botOpenDingTalkId.
func (a *Adapter) GroupBots(ctx context.Context, source platformapi.Source) ([]GroupMember, error) {
	if source.Type != "group" || strings.TrimSpace(source.Target) == "" {
		return nil, errGroupDirectory
	}
	profile, err := a.MessageEventProfile(ctx, source.Profile)
	if err != nil {
		return nil, errGroupDirectory
	}
	out, err := a.withProfile(profile).run(ctx, "chat", "group", "bots", "--group", source.Target, "--format", "json")
	if err != nil {
		return nil, errGroupDirectory
	}
	var page struct {
		Success bool `json:"success"`
		Result  struct {
			Bots []struct {
				ID   string `json:"botOpenDingTalkId"` // Message identity.
				Name string `json:"name"`              // Group display name.
			} `json:"bots"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &page) != nil || !page.Success || page.Result.Bots == nil {
		return nil, errGroupDirectory
	}
	bots := make([]GroupMember, 0, len(page.Result.Bots))
	seen := map[string]bool{}
	for _, bot := range page.Result.Bots {
		id := strings.TrimSpace(bot.ID)
		if id == "" {
			return nil, errGroupDirectory
		}
		if !seen[id] {
			seen[id] = true
			bots = append(bots, GroupMember{ID: id, Name: strings.TrimSpace(bot.Name)})
		}
	}
	return bots, nil
}
