package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/control"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/link"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/session"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
)

func main() {
	if err := control.Prepare(); err != nil {
		fmt.Fprintln(os.Stderr, "Bridge startup:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := control.Run(ctx, serve); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func serve(ctx context.Context, c control.Settings, b *control.Bridge) error {
	links, err := link.New(link.Options{LocalFile: c.LinkFile, CacheFile: "plugins/isthmus/links-cache.json", DisableGlobal: !c.GlobalLinking})
	if err != nil {
		b.Log("Cannot load account links. Check the link file and cache.")
		return err
	}
	skins, err := skin.New("plugins/isthmus/skins")
	if err != nil {
		return err
	}
	defer skins.Close()
	cfg := bedrock.Config{IdentityFile: "plugins/isthmus/identity.pem", ProxyProtocol: c.ProxyProtocol, Bind: c.Bind, Port: c.Port, Advertised: c.Advertised, TLSCert: c.TLSCert, TLSKey: c.TLSKey, Unverified: c.Unverified,
		Status: func() bedrock.Status {
			current := b.Settings()
			return bedrock.Status{MOTD: current.MOTD, Level: "Calcite", Players: b.Players(), MaxPlayers: current.PlayerLimit}
		}}
	for _, relay := range c.Relays {
		prefix, err := netip.ParsePrefix(relay)
		if err != nil {
			return err
		}
		cfg.Relays = append(cfg.Relays, prefix)
	}
	if c.Unverified {
		b.Log("Local tests only. Xbox verification is disabled.")
	}
	l, err := bedrock.Listen(cfg)
	if err != nil {
		b.Log("Cannot open the Bedrock listener. Check the bind, advertised IPs, TLS files and Xbox connectivity.")
		return err
	}
	b.Log("Isthmus is accepting Bedrock players")
	var players sync.WaitGroup
	refusals := make(chan struct{}, 8)
	// Disconnect admitted players with the shutdown reason before closing their transport.
	ctx, cancel := context.WithCancel(ctx)
	ctx = text.WithLanguages(ctx, "plugins/isthmus/lang", b.Log)
	incoming := make(chan *bedrock.Player)
	failed := make(chan error, 1)
	go func() {
		for {
			p, err := l.Accept()
			if err != nil {
				failed <- err
				return
			}
			select {
			case incoming <- p:
			case <-ctx.Done():
				_ = p.Close()
				return
			}
		}
	}()
	defer l.Close()
	defer players.Wait()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failed:
			return err
		case p := <-incoming:
			if !b.Admit() {
				refuse(&players, refusals, p)
				continue
			}
			players.Go(func() {
				defer b.Leave()
				defer func() {
					if recover() != nil {
						b.Log("A Bedrock session failed. Closing that connection.")
						_ = p.Close()
					}
				}()
				if p.Identity.Verified {
					result := links.Lookup(ctx, p.Identity.XUID)
					switch result.State {
					case link.Linked:
						p.Identity.UUID, p.Identity.Name = result.UUID, result.Name
						p.Identity.Properties = skins.Properties(p.Context(), result.UUID)
					case link.Unknown:
						_ = p.Disconnect("Account link check failed. Try again in a moment.")
						return
					}
				}
				session.Run(ctx, p, b.Settings(), skins, b.Log)
			})
		}
	}
}

// A graceful disconnect can take two seconds. Keep accepting new players
// even when all refusal slots are waiting for their clients to drain.
func refuse(players *sync.WaitGroup, slots chan struct{}, p interface {
	Disconnect(string) error
	Close() error
}) {
	select {
	case slots <- struct{}{}:
		players.Go(func() {
			defer func() { <-slots }()
			_ = p.Disconnect("Server full or restarting")
		})
	default:
		_ = p.Close()
	}
}
