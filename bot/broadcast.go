package bot

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	tele "gopkg.in/telebot.v3"
)

var broadcasting atomic.Bool

// registerBroadcast adds the owner-only /broadcast command. Reply to a message:
//
//	/broadcast         forward to all groups
//	/broadcast -copy   copy to all groups
//	/broadcast -user -copy   copy to users and groups
func (kb *KavyaBot) registerBroadcast() {
	kb.teleBot.Handle("/broadcast", func(c tele.Context) error {
		if c.Sender().ID != kb.cfg.OwnerID {
			return c.Reply("ye sirf owner kr skta h")
		}
		src := c.Message().ReplyTo
		if src == nil {
			return c.Reply("jis msg ko bhejna h uspe reply krke /broadcast -copy likho")
		}

		toUsers, asCopy := false, false
		for _, a := range c.Args() {
			switch a {
			case "-user":
				toUsers = true
			case "-copy":
				asCopy = true
			default:
				return c.Reply("sirf -user or -copy chalega")
			}
		}

		var ids []int64
		userMu.Lock()
		for id := range profiles {
			if id < 0 || toUsers {
				ids = append(ids, id)
			}
		}
		userMu.Unlock()

		if !broadcasting.CompareAndSwap(false, true) {
			return c.Reply("ek broadcast pehle se chal rha h")
		}
		defer broadcasting.Store(false)

		_ = c.Reply(fmt.Sprintf("📢 broadcast shuru %d chats me", len(ids)))

		send := func(id int64) error {
			var err error
			if asCopy {
				_, err = kb.teleBot.Copy(tele.ChatID(id), src)
			} else {
				_, err = kb.teleBot.Forward(tele.ChatID(id), src)
			}
			return err
		}

		users, chats, failed := 0, 0, 0
		for _, id := range ids {
			err := send(id)
			var flood tele.FloodError
			if errors.As(err, &flood) { // Telegram asked us to wait
				time.Sleep(time.Duration(flood.RetryAfter+1) * time.Second)
				err = send(id)
			}
			switch {
			case err != nil:
				failed++
			case id > 0:
				users++
			default:
				chats++
			}
			time.Sleep(100 * time.Millisecond)
		}

		return c.Reply(fmt.Sprintf("✅ ho gya\n👤 users: %d\n👥 gc: %d\n❌ fail: %d", users, chats, failed))
	})
}
