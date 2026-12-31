package xboardclient

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"goboard/internal/api/session"
	"goboard/internal/httpx"
	"goboard/internal/service"
	"goboard/internal/store/db"
)

func (h *Handler) invite(c *gin.Context, _ input) (any, error) {
	user := session.Current(c)
	o, err := h.Invites.Overview(c.Request.Context(), user)
	if err != nil {
		return nil, err
	}
	codes := []gin.H{}
	for _, code := range o.Codes {
		if code.UsedAt == nil {
			codes = append(codes, gin.H{
				"user_id": user.ID, "code": code.Code, "pv": code.Visits, "status": false, "created_at": code.CreatedAt.Unix(), "updated_at": code.CreatedAt.Unix(),
			})
		}
	}
	// 依次为邀请人数、累计佣金、确认中的佣金、佣金比例、可用佣金
	return gin.H{"codes": codes, "stat": []int64{o.Invitees, o.Earned, o.Pending, int64(o.Percent), user.CommissionBalance}}, nil
}

func (h *Handler) createInviteCode(c *gin.Context, _ input) (any, error) {
	return nil, h.Invites.Generate(c.Request.Context(), session.Current(c).ID)
}

func (h *Handler) listCommissions(c *gin.Context, in input) (any, error) {
	limit, err := in.int("page_size", 10)
	if err != nil {
		return nil, err
	}
	p, err := in.page("current", max(10, limit))
	if err != nil {
		return nil, err
	}
	rows, total, err := h.Commissions.Logs(c.Request.Context(), session.Current(c).ID, p)
	if err != nil {
		return nil, err
	}
	items := make([]gin.H, len(rows))
	for i, r := range rows {
		items[i] = gin.H{"id": r.ID, "trade_no": r.OrderNo, "order_amount": r.OrderAmount, "get_amount": r.Amount, "created_at": r.CreatedAt.Unix()}
	}
	return raw{"data": items, "total": total}, nil
}

func (h *Handler) transferCommission(c *gin.Context, in input) (any, error) {
	amount, err := in.int("transfer_amount", 0)
	if err != nil {
		return nil, err
	}
	return nil, h.Commissions.Transfer(c.Request.Context(), session.Current(c).ID, amount)
}

// withdraw 提现全部佣金余额。
func (h *Handler) withdraw(c *gin.Context, in input) (any, error) {
	_, err := h.Withdrawals.Request(c.Request.Context(), session.ActorOf(c), httpx.RequestLanguage(c), service.WithdrawalInput{
		Amount: session.Current(c).CommissionBalance, Method: in["withdraw_method"], Account: in["withdraw_account"],
	})
	return nil, err
}

// noticesPerPage 与 Xboard 相同，客户端据此计算页数。
const noticesPerPage = 5

func (h *Handler) listNotices(c *gin.Context, in input) (any, error) {
	p, err := in.page("current", noticesPerPage)
	if err != nil {
		return nil, err
	}
	rows, total, err := h.Notices.VisibleContents(c.Request.Context(), p)
	if err != nil {
		return nil, err
	}
	items := make([]gin.H, len(rows))
	for i, r := range rows {
		items[i] = gin.H{
			"id": r.ID, "title": r.Title, "content": r.Content, "img_url": httpx.OrNull(r.ImageUrl), "tags": append([]string{}, r.Tags...),
			"show": true, "popup": r.Popup, "sort": r.Sort, "created_at": r.CreatedAt.Unix(), "updated_at": r.UpdatedAt.Unix(),
		}
	}
	return raw{"data": items, "total": total}, nil
}

// categories 是按分类归组的文章，编码为以分类名为键的对象，保持分类的顺序。
type categories struct {
	names    []string
	articles map[string][]gin.H
}

func (s categories) MarshalJSON() ([]byte, error) {
	out := bytes.NewBufferString("{")
	for i, name := range s.names {
		if i > 0 {
			out.WriteByte(',')
		}
		key, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(s.articles[name])
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// knowledge 返回按分类归组的文章，有参数 id 时返回该文章，只有它包含正文。
func (h *Handler) knowledge(c *gin.Context, in input) (any, error) {
	ctx, user, lang := c.Request.Context(), session.Current(c), httpx.RequestLanguage(c)
	if in["id"] != "" {
		id, err := httpx.ParseID(in["id"])
		if err != nil {
			return nil, err
		}
		a, err := h.Knowledge.Read(ctx, user, id)
		if err != nil {
			return nil, err
		}
		return gin.H{
			"id": a.ID, "category": a.Category, "title": a.Title, "updated_at": a.UpdatedAt.Unix(),
			"body": strings.ReplaceAll(a.Body, service.RestrictedMark, lang.Text("此处内容需要有效订阅才能查看")),
		}, nil
	}
	language := string(lang)
	if httpx.SupportedLanguage(in["language"]) {
		language = in["language"]
	}
	_, rows, err := h.Knowledge.Search(ctx, user, language, in["keyword"])
	if err != nil {
		return nil, err
	}
	out := categories{articles: map[string][]gin.H{}}
	for _, r := range rows {
		if out.articles[r.Category] == nil {
			out.names = append(out.names, r.Category)
		}
		out.articles[r.Category] = append(out.articles[r.Category], gin.H{"id": r.ID, "category": r.Category, "title": r.Title, "updated_at": r.UpdatedAt.Unix()})
	}
	return out, nil
}

// ticketLevels 的下标是 Xboard 的工单级别。
var ticketLevels = []service.TicketLevel{service.TicketLow, service.TicketMedium, service.TicketHigh}

func newTicket(t *db.Ticket) gin.H {
	return gin.H{
		"id": t.ID, "user_id": t.UserID, "subject": t.Subject, "level": slices.Index(ticketLevels, service.TicketLevel(t.Level)),
		"status": flag(service.TicketStatus(t.Status) == service.TicketClosed), "reply_status": flag(service.TicketReplyStatus(t.ReplyStatus) == service.TicketReplied),
		"message": nil, "created_at": t.CreatedAt.Unix(), "updated_at": t.LastMessageAt.Unix(),
	}
}

// tickets 返回全部工单，有参数 id 时返回该工单，只有它包含消息。
func (h *Handler) tickets(c *gin.Context, in input) (any, error) {
	ctx, userID := c.Request.Context(), session.Current(c).ID
	if in["id"] != "" {
		id, err := httpx.ParseID(in["id"])
		if err != nil {
			return nil, err
		}
		t, rows, err := h.Tickets.OwnByID(ctx, userID, id, 0)
		if err != nil {
			return nil, err
		}
		messages := make([]gin.H, len(rows))
		for i, r := range rows {
			messages[i] = gin.H{
				"id": r.ID, "ticket_id": id, "is_me": !r.FromAdmin, "message": r.Content, "created_at": r.CreatedAt.Unix(), "updated_at": r.CreatedAt.Unix(),
			}
		}
		out := newTicket(&t)
		out["message"] = messages
		return out, nil
	}
	rows, _, err := h.Tickets.Own(ctx, userID, httpx.Page{Limit: maxRows})
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(rows))
	for i := range rows {
		out[i] = newTicket(&rows[i])
	}
	return out, nil
}

func (h *Handler) createTicket(c *gin.Context, in input) (any, error) {
	level, err := in.int("level", -1)
	if err != nil || level < 0 || level >= int64(len(ticketLevels)) {
		return nil, httpx.ErrBadRequest
	}
	_, err = h.Tickets.Create(c.Request.Context(), session.Current(c).ID, service.TicketInput{Subject: in["subject"], Level: ticketLevels[level], Content: in["message"]})
	return nil, err
}

func (h *Handler) replyTicket(c *gin.Context, in input) (any, error) {
	id, err := httpx.ParseID(in["id"])
	if err != nil {
		return nil, err
	}
	return nil, h.Tickets.Reply(c.Request.Context(), session.Current(c).ID, id, in["message"])
}

func (h *Handler) closeTicket(c *gin.Context, in input) (any, error) {
	id, err := httpx.ParseID(in["id"])
	if err != nil {
		return nil, err
	}
	return nil, h.Tickets.CloseOwn(c.Request.Context(), session.Current(c).ID, id)
}
