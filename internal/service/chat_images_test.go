package service_test

import (
	"bytes"
	"encoding/base64"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
	"image"
	"image/png"
	"testing"
)

func TestChatImages(t *testing.T) {
	s, a := chatProject(t)
	ctx := t.Context()
	other := testkit.User(t, s, "unrelated")
	other.User.CanChat = true
	var buf bytes.Buffer
	ok(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 7, 6))))
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	for _, bad := range [][]string{{"data:image/png;base64,abcd"}, {src, src, src, src, src, src}, {"https://example.org/p.png"}} {
		if _, err := s.Say(ctx, a, service.ChatInput{Images: bad}); err == nil {
			t.Fatal("invalid image accepted")
		}
	}
	one := must(s.Say(ctx, a, service.ChatInput{Images: []string{src, src}}))(t)
	two := must(s.Say(ctx, a, service.ChatInput{Thread: &one.Thread, Text: "text"}))(t)
	task := must(s.StartChat(ctx, one.Reply))(t)
	if len(task.Images) != 2 || task.Images[1] != src {
		t.Fatal("missing inputs")
	}
	_, msg, err := s.Thread(ctx, a, one.Thread)
	ok(t, err)
	if len(msg[0].Images) != 2 || len(msg[2].Images) != 0 {
		t.Fatal("history")
	}
	id := msg[0].ID
	if _, _, err := s.ChatImage(ctx, other, id, 0); err == nil {
		t.Fatal("not owner")
	}
	mime, data, err := s.ChatImage(ctx, a, id, 1)
	if err != nil || mime != "image/png" || !bytes.Equal(data, buf.Bytes()) {
		t.Fatal("content")
	}
	ok(t, s.FinishChat(ctx, task, service.ChatReply{Reply: "ok"}, 1, 1))
	if len(must(s.StartChat(ctx, two.Reply))(t).Images) > 0 {
		t.Fatal("carried forward")
	}
	ok(t, s.DeleteThread(ctx, a, one.Thread))
	if _, _, err := s.ChatImage(ctx, a, id, 0); err == nil {
		t.Fatal("orphan")
	}
}
