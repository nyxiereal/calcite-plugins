package session

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type retryForm uint32

type pendingForm struct {
	data    []byte
	retries int
	id      uint32
	until   time.Time
	submit  func(any)
	cancel  func()
}

type forms struct {
	*session
	next                      uint32
	active, settings, waiting pendingForm
}

func (f *forms) listen() {
	on(f.session, f.response)
	on(f.session, func(inventoryOpening) { f.close() })
	on(f.session, func(inventoryClosed) { f.present() })
	on(f.session, func(r retryForm) {
		if f.waiting.id == uint32(r) {
			f.present()
		}
	})
}

func (f *forms) close() {
	f.waiting = pendingForm{}
	if f.active.id != 0 {
		f.send(&packet.ClientBoundCloseForm{})
	}
	f.active = pendingForm{}
}

func (f *forms) show(body map[string]any, settings bool, submit func(any), cancel func()) {
	data, err := json.Marshal(body)
	if err != nil || len(data) > 60<<10 {
		return
	}
	p := pendingForm{until: time.Now().Add(5 * time.Minute), submit: submit, cancel: cancel}
	if settings {
		p.id = f.nextID()
		f.settings = p
		f.send(&packet.ServerSettingsResponse{FormID: p.id, FormData: data})
		return
	}
	f.close()
	p.data = data
	f.waiting = p
	f.present()
}

func (f *forms) nextID() uint32 {
	f.next++
	if f.next == 0 {
		f.next++
	}
	return f.next
}

func (f *forms) present() {
	p := f.waiting
	if p.data == nil {
		return
	}
	if time.Now().After(p.until) {
		f.waiting = pendingForm{}
		return
	}
	if f.inventory.closeForForm() {
		return
	}
	f.waiting = pendingForm{}
	p.id = f.nextID()
	f.active = p
	f.send(&packet.ModalFormRequest{FormID: p.id, FormData: p.data})
}

func (f *forms) response(p *packet.ModalFormResponse) {
	if p.FormID == 0 {
		return
	}
	target := &f.active
	if p.FormID == f.settings.id {
		target = &f.settings
	}
	if target.id != p.FormID {
		return
	}
	pending := *target
	*target = pendingForm{}
	if time.Now().After(pending.until) {
		return
	}
	data, ok := p.ResponseData.Value()
	reason, cancel := p.CancelReason.Value()
	if cancel && reason == packet.ModalFormCancelReasonUserBusy && pending.data != nil && pending.retries < 7 {
		pending.retries++
		f.waiting = pending
		// Configuration forms can precede the first play tick.
		ctx, results, id := f.ctx, f.results, retryForm(pending.id)
		time.AfterFunc(150*time.Millisecond, func() {
			select {
			case results <- id:
			case <-ctx.Done():
			}
		})
		return
	}
	var value any
	if cancel || !ok || len(data) > 16384 || !utf8.Valid(data) || json.Unmarshal(data, &value) != nil || value == nil {
		if pending.cancel != nil {
			pending.cancel()
		}
		return
	}
	pending.submit(value)
}

func (f *forms) simple(title, body string, labels []string, submit func(int), cancel func()) {
	buttons := make([]map[string]string, min(len(labels), 64))
	for i := range buttons {
		buttons[i] = map[string]string{"text": text.Clip(labels[i], 256)}
	}
	f.show(map[string]any{"type": "form", "title": text.Clip(title, 256), "content": text.Clip(body, 8192), "buttons": buttons}, false, func(v any) {
		if n, ok := formIndex(v, len(buttons)); ok {
			submit(n)
		}
	}, cancel)
}

func formIndex(v any, size int) (int, bool) {
	n, ok := v.(float64)
	return int(n), ok && n >= 0 && n < float64(size) && float64(int(n)) == n
}

func (f *forms) modal(title, body, yes, no string, submit func(bool), cancel func()) {
	f.show(map[string]any{"type": "modal", "title": text.Clip(title, 256), "content": text.Clip(body, 8192), "button1": text.Clip(yes, 256), "button2": text.Clip(no, 256)}, false, func(v any) {
		if b, ok := v.(bool); ok {
			submit(b)
		}
	}, cancel)
}

type formField map[string]any

func (f *forms) custom(title string, fields []formField, settings bool, submit func([]any), cancel func()) {
	if len(fields) > 64 {
		return
	}
	f.show(map[string]any{"type": "custom_form", "title": text.Clip(title, 256), "content": fields}, settings, func(v any) {
		values, ok := v.([]any)
		if !ok || len(values) != len(fields) {
			return
		}
		for i, field := range fields {
			value := values[i]
			switch field["type"] {
			case "label":
				if value != nil {
					return
				}
			case "toggle":
				if _, ok := value.(bool); !ok {
					return
				}
			case "input":
				if s, ok := value.(string); !ok || len(s) > 1024 {
					return
				}
			case "step_slider":
				if _, ok := formIndex(value, len(field["steps"].([]string))); !ok {
					return
				}
			case "dropdown":
				if _, ok := formIndex(value, len(field["options"].([]string))); !ok {
					return
				}
			case "slider":
				if n, ok := value.(float64); !ok || n < field["min"].(float64) || n > field["max"].(float64) {
					return
				}
			default:
				return
			}
		}
		submit(values)
	}, cancel)
}
