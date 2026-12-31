package sogaclient

import (
	"github.com/gin-gonic/gin"

	"goboard/internal/api/session"
	"goboard/internal/billing"
	"goboard/internal/httpx"
	"goboard/internal/service"
	"goboard/internal/store/db"
)

// periods 是周期在 soga-client-v1 中的名称，按显示顺序排列。
var periods = []struct {
	name   string
	period billing.Period
}{
	{"month", billing.Monthly}, {"quarter", billing.Quarterly}, {"half_year", billing.HalfYearly}, {"year", billing.Yearly},
	{"two_year", billing.TwoYearly}, {"three_year", billing.ThreeYearly}, {"onetime", billing.Onetime}, {"reset_traffic", billing.ResetTraffic},
}

func periodName(p billing.Period) string {
	for _, v := range periods {
		if v.period == p {
			return v.name
		}
	}
	panic("未知周期：" + string(p))
}

type price struct {
	Period string `json:"period"`
	Amount int64  `json:"amount"`
}

type plan struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	Content        *string `json:"content"`
	TransferEnable int64   `json:"transfer_enable"`
	DeviceLimit    *int32  `json:"device_limit"`
	SpeedLimit     *int32  `json:"speed_limit"`
	SoldOut        bool    `json:"sold_out"`
	// Prices 只包含用户能购买的周期，名额已满时仍然列出
	Prices []price `json:"prices"`
}

func (h *Handler) newPlan(c *gin.Context, p *service.PlanOffer) plan {
	out := plan{
		ID: p.ID, Name: p.Name, Content: httpx.OrNull(h.Settings.Get().DescribePlan(&p.Plan, httpx.RequestLanguage(c))), TransferEnable: p.TrafficLimit, DeviceLimit: p.DeviceLimit,
		SpeedLimit: p.SpeedLimit, SoldOut: p.Availability == service.PlanSoldOut, Prices: []price{},
	}
	for _, v := range periods {
		if p.Purchasable(v.period) {
			out.Prices = append(out.Prices, price{v.name, p.Prices[v.period]})
		}
	}
	return out
}

// visitor 返回请求的账号，没有带令牌时为 nil。令牌失效时返回错误，使客户端重新登录。
func (h *Handler) visitor(c *gin.Context) (*db.User, error) {
	if c.GetHeader("Authorization") == "" {
		return nil, nil
	}
	if err := h.sessions().Authenticate(c); err != nil {
		return nil, err
	}
	return session.Current(c), nil
}

// listPlans 只返回有周期可以购买的套餐。
func (h *Handler) listPlans(c *gin.Context) (any, error) {
	user, err := h.visitor(c)
	if err != nil {
		return nil, err
	}
	var offers []service.PlanOffer
	if user == nil {
		offers, err = h.Orders.PublicOffers(c.Request.Context())
	} else {
		offers, err = h.Orders.Offers(c.Request.Context(), user)
	}
	if err != nil {
		return nil, err
	}
	out := []plan{}
	for i := range offers {
		if p := h.newPlan(c, &offers[i]); len(p.Prices) > 0 {
			out = append(out, p)
		}
	}
	return out, nil
}

func (h *Handler) getPlan(c *gin.Context) (any, error) {
	id, err := httpx.ParseID(c.Query("id"))
	if err != nil {
		return nil, err
	}
	user, err := h.visitor(c)
	if err != nil {
		return nil, err
	}
	offer, err := h.Orders.Offer(c.Request.Context(), user, id)
	if err != nil {
		return nil, err
	}
	return h.newPlan(c, offer), nil
}

type orderInput struct {
	PlanID     int64  `json:"plan_id"`
	Period     string `json:"period"`
	CouponCode string `json:"coupon_code"`
}

func (in orderInput) request() (service.OrderRequest, error) {
	for _, v := range periods {
		if v.name == in.Period {
			return service.OrderRequest{PlanID: in.PlanID, Period: v.period, CouponCode: in.CouponCode}, nil
		}
	}
	return service.OrderRequest{}, httpx.Invalid("该套餐不提供所选周期")
}

func (h *Handler) checkCoupon(c *gin.Context) (any, error) {
	in, err := bind[struct {
		orderInput
		Code string `json:"code"`
	}](c)
	if err != nil {
		return nil, err
	}
	if in.Code == "" {
		return nil, httpx.ErrBadRequest
	}
	in.CouponCode = in.Code
	req, err := in.request()
	if err != nil {
		return nil, err
	}
	quote, err := h.Orders.Preview(c.Request.Context(), session.Current(c).ID, c.ClientIP(), req)
	if err != nil {
		return nil, err
	}
	coupon := quote.Coupon()
	return gin.H{"name": coupon.Name, "type": coupon.Type, "value": coupon.Value}, nil
}

func (h *Handler) createOrder(c *gin.Context) (any, error) {
	in, err := bind[orderInput](c)
	if err != nil {
		return nil, err
	}
	req, err := in.request()
	if err != nil {
		return nil, err
	}
	no, err := h.Orders.CreateAtCurrentPrice(c.Request.Context(), session.Current(c).ID, c.ClientIP(), req)
	if err != nil {
		return nil, err
	}
	return gin.H{"trade_no": no}, nil
}

func orderStatus(s billing.OrderStatus) string {
	switch s {
	case billing.OrderPending, billing.OrderProcessing, billing.OrderCompleted, billing.OrderCancelled:
		return string(s)
	case billing.OrderSurplused:
		return "discounted"
	default:
		panic("未知订单状态：" + string(s))
	}
}

func newOrder(o *db.Order) gin.H {
	return gin.H{
		"trade_no": o.OrderNo, "plan": gin.H{"id": o.PlanID, "name": o.PlanName}, "period": periodName(o.Period), "status": orderStatus(o.Status),
		"total_amount": o.TotalAmount, "discount_amount": o.CouponDiscount + o.UserDiscount,
		// 折抵超出应付金额的部分存入余额，没有用于本订单
		"surplus_amount": o.SurplusAmount - o.SurplusCredit, "balance_amount": o.BalanceAmount, "handling_amount": o.HandlingAmount,
		"created_at": o.CreatedAt.Unix(), "paid_at": httpx.Unix(o.PaidAt),
	}
}

func (h *Handler) listOrders(c *gin.Context) (any, error) {
	p, err := httpx.NewPage(c)
	if err != nil {
		return nil, err
	}
	rows, total, err := h.Orders.UserOrders(c.Request.Context(), session.Current(c).ID, billing.OrderStatus(c.Query("status")), p)
	if err != nil {
		return nil, err
	}
	items := make([]gin.H, len(rows))
	for i := range rows {
		items[i] = newOrder(&rows[i])
	}
	return page{items, total, p}, nil
}

func (h *Handler) getOrder(c *gin.Context) (any, error) {
	o, err := h.Orders.ByNo(c.Request.Context(), session.Current(c).ID, c.Query("trade_no"))
	if err != nil {
		return nil, err
	}
	return newOrder(o), nil
}

func (h *Handler) cancelOrder(c *gin.Context) (any, error) {
	in, err := bind[struct {
		TradeNo string `json:"trade_no"`
	}](c)
	if err != nil {
		return nil, err
	}
	return nil, h.Orders.CancelByNo(c.Request.Context(), session.Current(c).ID, in.TradeNo)
}

func (h *Handler) listPaymentMethods(c *gin.Context) (any, error) {
	methods, err := h.Payments.Available(c.Request.Context())
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(methods))
	for i, m := range methods {
		out[i] = gin.H{
			"id": m.ID, "name": m.Name, "icon": httpx.OrNull(m.IconUrl), "handling_fee_fixed": m.FeeFixed,
			"handling_fee_percent": float64(m.FeeRate) / 100, "stripe_public_key": nil,
		}
	}
	return out, nil
}

func (h *Handler) checkout(c *gin.Context) (any, error) {
	in, err := bind[struct {
		TradeNo string `json:"trade_no"`
		Method  int64  `json:"method"`
	}](c)
	if err != nil {
		return nil, err
	}
	out, err := h.Payments.CheckoutAtCurrentPrice(c.Request.Context(), session.Current(c).ID, in.TradeNo, in.Method)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return gin.H{"type": "paid", "url": nil}, nil
	}
	return gin.H{"type": out.Kind, "url": out.Target}, nil
}

type giftInput struct {
	Code string `json:"code"`
}

// checkGiftCard 在不能兑换时返回错误，其中有具体的原因。
func (h *Handler) checkGiftCard(c *gin.Context) (any, error) {
	in, err := bind[giftInput](c)
	if err != nil {
		return nil, err
	}
	o, err := h.GiftCards.Check(c.Request.Context(), session.Current(c).ID, c.ClientIP(), in.Code)
	if err != nil {
		return nil, err
	}
	out := gin.H{
		"name": o.Template.Name, "description": httpx.OrNull(o.Describe(httpx.RequestLanguage(c))), "can_redeem": true, "reason": nil,
		"balance": httpx.OrNull(o.Reward.Balance), "transfer_enable": httpx.OrNull(o.Reward.Traffic), "expire_days": httpx.OrNull(o.Reward.Days),
		"device_limit": httpx.OrNull(o.Reward.Devices), "plan_name": nil, "plan_days": nil, "reset_traffic": o.Reward.ResetTraffic,
	}
	if o.Plan != nil {
		out["plan_name"], out["plan_days"] = o.Plan.Name, o.Template.PlanDays
	}
	return out, nil
}

func (h *Handler) redeemGiftCard(c *gin.Context) (any, error) {
	in, err := bind[giftInput](c)
	if err != nil {
		return nil, err
	}
	_, err = h.GiftCards.Redeem(c.Request.Context(), session.Current(c).ID, c.ClientIP(), in.Code)
	return nil, err
}

// maxGiftHistory 是返回的兑换记录数，该接口不分页。
const maxGiftHistory = 100

func (h *Handler) listGiftHistory(c *gin.Context) (any, error) {
	rows, _, err := h.GiftCards.History(c.Request.Context(), session.Current(c).ID, httpx.Page{Limit: maxGiftHistory})
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(rows))
	for i, r := range rows {
		out[i] = gin.H{
			"id": r.GiftCardUsage.ID, "code": "****" + r.Code[len(r.Code)-4:], "name": r.TemplateName,
			"created_at": r.GiftCardUsage.CreatedAt.Unix(),
		}
	}
	return out, nil
}
