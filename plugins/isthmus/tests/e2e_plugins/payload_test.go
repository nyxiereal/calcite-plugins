//go:build linux

package plugins

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func TestPluginChannels(t *testing.T) {
	s := start(t)
	b := join(t, "Nearby")
	c, err := java.Dial(t.Context(), java.Options{Address: "127.0.0.1:28300", Secret: s.secret, ViewDistance: 3, Identity: model.Identity{Name: "Modded", Address: "127.0.0.1", UUID: uuid.New()}})
	check(t, err)
	defer c.Close()
	b.see("Modded")
	loaded, vr, voice := false, false, false
	deadline := time.After(10 * time.Second)
	for !vr || !voice {
		select {
		case <-deadline:
			t.Fatalf("loaded %t, Vivecraft %t, Phonolite %t", loaded, vr, voice)
		case e, ok := <-c.Events():
			if !ok {
				t.Fatal(c.Err())
			}
			switch event := e.(type) {
			case java.Chunk:
				if !loaded {
					check(t, c.PlayerLoaded())
					check(t, c.CustomPayload("minecraft:register", []byte("vivecraft:data\x00voicechat:secret\x00voicechat:states\x00voicechat:state")))
					check(t, c.CustomPayload("vivecraft:data", []byte("\x00Test VR\n10\n0")))
					check(t, c.CustomPayload("voicechat:request_secret", []byte{0, 0, 0, 20}))
					loaded = true
				}
			case java.CustomPayload:
				switch event.Channel {
				case "vivecraft:data":
					if len(event.Data) > 1 && event.Data[0] == 0 {
						vr = true
					}
				case "voicechat:secret":
					voice = len(event.Data) > 16
				}
			}
		}
	}
	b.command("vivecraft")
	b.text("Modded")
	s.checkpoint(b, "mods")
}
