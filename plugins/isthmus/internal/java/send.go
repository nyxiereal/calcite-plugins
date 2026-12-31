package java

import (
	"errors"
	"strings"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func clientSettings(locale string, distance int) (packet, error) {
	if !validString(locale, 16) || distance < 2 || distance > 32 {
		return nil, errors.New("invalid Java client settings")
	}
	var p packet
	p.str(locale)
	return append(p, byte(distance), 0, 1, 127, 1, 0, 1, 0), nil
}

func (c *Client) Settings(locale string, distance int) error {
	p, err := clientSettings(locale, distance)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.playing {
		return ErrNotPlaying
	}
	c.settings = p
	return c.write(append(packet{14}, p...))
}

// Move sends any of the four movement variants. Nil fields leave that value unchanged.
func (c *Client) Move(sequence uint64, pos *model.Vec3, rot *model.Rotation, onGround, horizontalCollision bool) error {
	return c.move(sequence, pos, rot, onGround, horizontalCollision, false)
}

// MoveAndEndTick writes a tick atomically. A teleport invalidates movement queued before it.
func (c *Client) MoveAndEndTick(sequence uint64, pos *model.Vec3, rot *model.Rotation, onGround, horizontalCollision bool) error {
	return c.move(sequence, pos, rot, onGround, horizontalCollision, true)
}

func (c *Client) move(sequence uint64, pos *model.Vec3, rot *model.Rotation, onGround, horizontalCollision, end bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.playing {
		return ErrNotPlaying
	}
	if sequence != c.position.Sequence {
		if end {
			return c.write(packet{13})
		}
		return nil
	}
	next := c.position
	p := packet{33}
	if pos != nil {
		p[0] = 30
		p.vec(*pos)
		next.Pos = *pos
	}
	if rot != nil {
		if pos != nil {
			p[0] = 31
		} else {
			p[0] = 32
		}
		p.rot(*rot)
		next.Rotation = *rot
	}
	if !next.valid() {
		return errors.New("invalid Java position")
	}
	var flags byte
	if onGround {
		flags |= 1
	}
	if horizontalCollision {
		flags |= 2
	}
	c.position = next
	if end {
		return c.write(append(p, flags), packet{13})
	}
	return c.write(append(p, flags))
}

// EndTick should follow the last movement or input packet of each game tick.
func (c *Client) EndTick() error { return c.send(packet{13}) }

func (c *Client) PlayerLoaded() error { return c.send(packet{44}) }

func (c *Client) Respawn() error { return c.send(packet{12, 0}) }

type PlayerInput struct{ Forward, Backward, Left, Right, Jump, Sneak, Sprint bool }

func (c *Client) Input(input PlayerInput) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.playing {
		return ErrNotPlaying
	}
	var flags byte
	for bit, down := range [...]bool{input.Forward, input.Backward, input.Left, input.Right, input.Jump, input.Sneak, input.Sprint} {
		if down {
			flags |= 1 << bit
		}
	}
	p := packet{43, flags}
	if c.sprint == input.Sprint {
		return c.write(p)
	}
	c.sprint = input.Sprint
	action := int32(2)
	if c.sprint {
		action = 1
	}
	return c.write(p, c.playerCommand(action, 0))
}

func (c *Client) playerCommand(action, data int32) packet {
	p := packet{42}
	p.vi(c.entityID)
	p.vi(action)
	p.vi(data)
	return p
}

func (c *Client) StartGliding() error { return c.commandAction(6, 0) }
func (c *Client) StopSleeping() error { return c.commandAction(0, 0) }
func (c *Client) commandAction(action, data int32) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.playing {
		return ErrNotPlaying
	}
	return c.write(c.playerCommand(action, data))
}

func (c *Client) SetFlying(flying bool) error {
	if flying {
		return c.send(packet{40, 2})
	}
	return c.send(packet{40, 0})
}

func validChat(text string, n int) bool {
	return text != "" && validString(text, n) && strings.IndexFunc(text, func(ch rune) bool { return ch < 32 || ch == 127 || ch == '§' }) < 0
}

func (c *Client) Chat(text string) error {
	if !validChat(text, 256) {
		return errors.New("invalid Java chat")
	}
	p := packet{9}
	p.str(text)
	p.long(time.Now().UnixMilli())
	p.long(0)
	// No signature and an empty LastSeenUpdate.
	return c.send(append(p, 0, 0, 0, 0, 0, 0))
}

// Command accepts a command with or without the leading slash.
func (c *Client) Command(command string) error {
	command = strings.TrimPrefix(command, "/")
	if !validChat(command, 32767) {
		return errors.New("invalid Java command")
	}
	p := packet{7}
	p.str(command)
	return c.send(p)
}
