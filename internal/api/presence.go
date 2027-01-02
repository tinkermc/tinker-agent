package api

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect/v2"

	tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
	"github.com/tinkermc/tinker-agent/internal/auth"
	"github.com/tinkermc/tinker-agent/internal/presence"
)

// Presence relays live cursors between users of the same Agent and server.
type Presence struct {
	tinkerv1connect.UnimplementedPresenceServiceHandler
	Store *auth.Store
	Hub   *presence.Hub
}

func NewPresence(store *auth.Store, hub *presence.Hub) *Presence {
	return &Presence{Store: store, Hub: hub}
}

func (p *Presence) WatchCursors(ctx context.Context, req *tinkerv1.WatchCursorsRequest, stream tinkerv1connect.PresenceServiceWatchCursorsServerStream) error {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	serverID := strings.TrimSpace(req.ServerId)
	clientID := strings.TrimSpace(req.ClientId)
	if serverID == "" || clientID == "" {
		return connect.NewError(connect.CodeInvalidArgument, "server id and client id are required")
	}
	if len(clientID) > 128 {
		return connect.NewError(connect.CodeInvalidArgument, "client id is too long")
	}
	key := presenceKey(principal, clientID)
	updates, leave, _ := p.Hub.Join(serverID, key)
	defer leave()

	send := func() error {
		if !p.Store.GetSettings().LiveCursorsEnabled {
			return stream.Send(&tinkerv1.WatchCursorsResponse{Enabled: false})
		}
		snapshot := p.Hub.Snapshot(serverID, key)
		out := make([]*tinkerv1.Cursor, 0, len(snapshot))
		for _, c := range snapshot {
			out = append(out, toProtoCursor(c))
		}
		return stream.Send(&tinkerv1.WatchCursorsResponse{Enabled: true, Cursors: out})
	}
	if err := send(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-updates:
			if err := send(); err != nil {
				return err
			}
		}
	}
}

func (p *Presence) UpdateCursor(ctx context.Context, req *tinkerv1.UpdateCursorRequest) (*tinkerv1.UpdateCursorResponse, error) {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	serverID := strings.TrimSpace(req.ServerId)
	clientID := strings.TrimSpace(req.ClientId)
	if serverID == "" || clientID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "server id and client id are required")
	}
	if len(clientID) > 128 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "client id is too long")
	}
	if math.IsNaN(req.X) || math.IsInf(req.X, 0) || math.IsNaN(req.Y) || math.IsInf(req.Y, 0) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "cursor position is invalid")
	}
	if !p.Store.GetSettings().LiveCursorsEnabled {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "live cursors are disabled")
	}
	activity := strings.TrimSpace(req.Activity)
	if utf8.RuneCountInString(activity) > 64 {
		activity = string([]rune(activity)[:64])
	}
	page := strings.TrimSpace(req.Page)
	if utf8.RuneCountInString(page) > 64 {
		page = string([]rune(page)[:64])
	}
	image := strings.TrimSpace(req.Image)
	if len(image) > 2048 {
		image = image[:2048]
	}
	x := math.Max(0, math.Min(1, req.X))
	y := math.Max(0, math.Min(1, req.Y))
	username, color, master := cursorIdentity(principal)
	p.Hub.Update(presence.Cursor{
		Key:         presenceKey(principal, clientID),
		ClientID:    clientID,
		Username:    username,
		Color:       color,
		Master:      master,
		ServerID:    serverID,
		X:           x,
		Y:           y,
		Activity:    activity,
		Page:        page,
		Image:       image,
		UpdatedAtMS: uint64(time.Now().UnixMilli()),
	})
	return &tinkerv1.UpdateCursorResponse{}, nil
}

func presenceKey(p *auth.Principal, clientID string) string {
	if p.Master || p.User == nil {
		return "master:" + clientID
	}
	return "user:" + p.User.ID + ":" + clientID
}

func cursorIdentity(p *auth.Principal) (username, color string, master bool) {
	if p.Master || p.User == nil {
		return "Master", "amber", true
	}
	color = "blue"
	if p.Can(auth.PermAdministrator) {
		color = "amber"
	} else {
		highest := int32(-1)
		for _, role := range p.Roles {
			if role.Position >= highest && role.Color != "" {
				highest = role.Position
				color = role.Color
			}
		}
	}
	return p.User.Username, color, false
}

func toProtoCursor(c presence.Cursor) *tinkerv1.Cursor {
	return &tinkerv1.Cursor{
		ClientId:    c.ClientID,
		Username:    c.Username,
		Color:       c.Color,
		Master:      c.Master,
		ServerId:    c.ServerID,
		X:           c.X,
		Y:           c.Y,
		Activity:    c.Activity,
		UpdatedAtMs: c.UpdatedAtMS,
		Page:        c.Page,
		Image:       c.Image,
	}
}
