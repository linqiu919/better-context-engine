package httpapi

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Accounts without a picture of their own get one of the characters that ship
// with the console (ui/public/avatars). It is worked out from the order the
// accounts were created in, so it stays the same everywhere, nobody shares one
// until all are taken, and nothing is written to the account. Only a character
// the user picks is stored, as the avatar address.

const avatarPath = "/avatars/"

var avatarNames = []string{"kai", "mio", "aoi", "ren", "noa", "mira", "sora", "lumi", "sota", "aster", "pax", "juno", "moon-cat", "comet-shiba", "cloud-bunny", "ember-fox", "rain-frog", "star-duck"}

func builtinAvatar(address string) bool { return strings.HasPrefix(address, avatarPath) }

// withAvatar fills in the default picture for a response. The result must not
// be stored.
func (s *Server) withAvatar(ctx context.Context, user domain.User) domain.User {
	if user.AvatarURL != "" {
		return user
	}
	s.avatarMu.Lock()
	defer s.avatarMu.Unlock()
	if _, known := s.avatarOrder[user.ID]; !known {
		users, err := s.store.ListUsers(ctx)
		if err != nil {
			return user
		}
		s.avatarOrder = avatarOrder(users)
	}
	if at, known := s.avatarOrder[user.ID]; known {
		user.AvatarURL = avatarPath + avatarNames[at%len(avatarNames)] + ".png"
	}
	return user
}

func avatarOrder(users []domain.User) map[string]int {
	users = slices.Clone(users)
	slices.SortFunc(users, func(a, b domain.User) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	order := make(map[string]int, len(users))
	for i, u := range users {
		order[u.ID] = i
	}
	return order
}
