package sogaclient

import (
	"strings"

	"github.com/gin-gonic/gin"

	"goboard/internal/api/session"
	"goboard/internal/httpx"
	"goboard/internal/service"
	"goboard/internal/store/db"
	"goboard/internal/subscribe"
)

func (h *Handler) servers(c *gin.Context) (any, error) {
	servers, err := h.Subscriptions.AppServers(c.Request.Context(), session.Current(c))
	if err != nil {
		return nil, err
	}
	return gin.H{"servers": servers, "router": subscribe.SogaClientRouter()}, nil
}

func (h *Handler) invite(c *gin.Context) (any, error) {
	user := session.Current(c)
	o, err := h.Invites.Overview(c.Request.Context(), user)
	if err != nil {
		return nil, err
	}
	codes := []gin.H{}
	for _, code := range o.Codes {
		if code.UsedAt == nil {
			codes = append(codes, gin.H{"code": code.Code, "pv": code.Visits, "created_at": code.CreatedAt.Unix()})
		}
	}
	return gin.H{
		"codes": codes, "invited_users": o.Invitees, "commission_rate": o.Percent, "total_commission": o.Earned,
		"pending_commission": o.Pending, "available_commission": user.CommissionBalance,
	}, nil
}

func (h *Handler) createInviteCode(c *gin.Context) (any, error) {
	return nil, h.Invites.Generate(c.Request.Context(), session.Current(c).ID)
}

func (h *Handler) listCommissions(c *gin.Context) (any, error) {
	p, err := httpx.NewPage(c)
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
	return page{items, total, p}, nil
}

func (h *Handler) transferCommission(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Amount int64 `json:"amount"`
	}](c)
	if err != nil {
		return nil, err
	}
	return nil, h.Commissions.Transfer(c.Request.Context(), session.Current(c).ID, in.Amount)
}

// withdraw 提现全部佣金余额。
func (h *Handler) withdraw(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Method  string `json:"method"`
		Account string `json:"account"`
	}](c)
	if err != nil {
		return nil, err
	}
	_, err = h.Withdrawals.Request(c.Request.Context(), session.ActorOf(c), httpx.RequestLanguage(c), service.WithdrawalInput{
		Amount: session.Current(c).CommissionBalance, Method: in.Method, Account: in.Account,
	})
	return nil, err
}

func (h *Handler) listNotices(c *gin.Context) (any, error) {
	p, err := httpx.NewPage(c)
	if err != nil {
		return nil, err
	}
	rows, total, err := h.Notices.VisibleContents(c.Request.Context(), p)
	if err != nil {
		return nil, err
	}
	items := make([]gin.H, len(rows))
	for i, r := range rows {
		items[i] = gin.H{"id": r.ID, "title": r.Title, "content": r.Content, "img_url": httpx.OrNull(r.ImageUrl), "created_at": r.CreatedAt.Unix()}
	}
	return page{items, total, p}, nil
}

type article struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updated_at"`
}

type category struct {
	Name     string    `json:"category"`
	Articles []article `json:"articles"`
}

func (h *Handler) listKnowledge(c *gin.Context) (any, error) {
	_, rows, err := h.Knowledge.Search(c.Request.Context(), session.Current(c), string(httpx.RequestLanguage(c)), c.Query("keyword"))
	if err != nil {
		return nil, err
	}
	categories, index := []category{}, map[string]int{}
	for _, r := range rows {
		i, ok := index[r.Category]
		if !ok {
			i = len(categories)
			index[r.Category] = i
			categories = append(categories, category{Name: r.Category})
		}
		categories[i].Articles = append(categories[i].Articles, article{r.ID, r.Title, r.UpdatedAt.Unix()})
	}
	return categories, nil
}

func (h *Handler) getArticle(c *gin.Context) (any, error) {
	id, err := httpx.ParseID(c.Query("id"))
	if err != nil {
		return nil, err
	}
	a, err := h.Knowledge.Read(c.Request.Context(), session.Current(c), id)
	if err != nil {
		return nil, err
	}
	lang := httpx.RequestLanguage(c)
	return gin.H{
		"id": a.ID, "category": a.Category, "title": a.Title, "updated_at": a.UpdatedAt.Unix(),
		"body": strings.ReplaceAll(a.Body, service.RestrictedMark, lang.Text("此处内容需要有效订阅才能查看")),
	}, nil
}

// ticketLevels 的下标是 soga-client-v1 中的级别。
var ticketLevels = [...]service.TicketLevel{service.TicketLow, service.TicketMedium, service.TicketHigh}

type ticket struct {
	ID        int64  `json:"id"`
	Subject   string `json:"subject"`
	Level     int    `json:"level"`
	IsClosed  bool   `json:"is_closed"`
	IsReplied bool   `json:"is_replied"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

func newTicket(t *db.Ticket) ticket {
	out := ticket{
		ID: t.ID, Subject: t.Subject, IsClosed: service.TicketStatus(t.Status) == service.TicketClosed,
		IsReplied: service.TicketReplyStatus(t.ReplyStatus) == service.TicketReplied,
		CreatedAt: t.CreatedAt.Unix(), UpdatedAt: t.LastMessageAt.Unix(),
	}
	for i, level := range ticketLevels {
		if string(level) == t.Level {
			out.Level = i
		}
	}
	return out
}

func (h *Handler) listTickets(c *gin.Context) (any, error) {
	p, err := httpx.NewPage(c)
	if err != nil {
		return nil, err
	}
	rows, total, err := h.Tickets.Own(c.Request.Context(), session.Current(c).ID, p)
	if err != nil {
		return nil, err
	}
	items := make([]ticket, len(rows))
	for i := range rows {
		items[i] = newTicket(&rows[i])
	}
	return page{items, total, p}, nil
}

type ticketMessage struct {
	ID        int64  `json:"id"`
	IsMe      bool   `json:"is_me"`
	Message   string `json:"message"`
	CreatedAt int64  `json:"created_at"`
}

func (h *Handler) getTicket(c *gin.Context) (any, error) {
	id, err := httpx.ParseID(c.Query("id"))
	if err != nil {
		return nil, err
	}
	t, rows, err := h.Tickets.OwnByID(c.Request.Context(), session.Current(c).ID, id, 0)
	if err != nil {
		return nil, err
	}
	messages := make([]ticketMessage, len(rows))
	for i, r := range rows {
		messages[i] = ticketMessage{r.ID, !r.FromAdmin, r.Content, r.CreatedAt.Unix()}
	}
	return struct {
		ticket
		Messages []ticketMessage `json:"messages"`
	}{newTicket(&t), messages}, nil
}

func (h *Handler) createTicket(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Subject string `json:"subject"`
		Level   int    `json:"level"`
		Message string `json:"message"`
	}](c)
	if err != nil {
		return nil, err
	}
	if in.Level < 0 || in.Level >= len(ticketLevels) {
		return nil, httpx.ErrBadRequest
	}
	id, err := h.Tickets.Create(c.Request.Context(), session.Current(c).ID, service.TicketInput{Subject: in.Subject, Level: ticketLevels[in.Level], Content: in.Message})
	if err != nil {
		return nil, err
	}
	return gin.H{"id": id}, nil
}

func (h *Handler) replyTicket(c *gin.Context) (any, error) {
	in, err := bind[struct {
		ID      int64  `json:"id"`
		Message string `json:"message"`
	}](c)
	if err != nil {
		return nil, err
	}
	return nil, h.Tickets.Reply(c.Request.Context(), session.Current(c).ID, in.ID, in.Message)
}

func (h *Handler) closeTicket(c *gin.Context) (any, error) {
	in, err := bind[struct {
		ID int64 `json:"id"`
	}](c)
	if err != nil {
		return nil, err
	}
	return nil, h.Tickets.CloseOwn(c.Request.Context(), session.Current(c).ID, in.ID)
}
