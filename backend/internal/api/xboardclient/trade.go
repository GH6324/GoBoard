package xboardclient

import (
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	"goboard/internal/api/session"
	"goboard/internal/billing"
	"goboard/internal/httpx"
	"goboard/internal/pay"
	"goboard/internal/service"
	"goboard/internal/store/db"
)

// maxRows 是不分页的列表最多返回的条数，最近的在前。
const maxRows = 500

const gib = 1 << 30

func periodName(p billing.Period) string {
	for name, period := range service.LegacyPeriods {
		if period == p {
			return name
		}
	}
	panic("未知周期：" + string(p))
}

// resetMethod 返回 Xboard 的流量重置方式，null 表示跟随系统设置。
func resetMethod(m service.ResetMethod) any {
	switch m {
	case service.ResetSystem:
		return nil
	case service.ResetMonthlyFirst:
		return 0
	case service.ResetMonthlyAnniversary:
		return 1
	case service.ResetNever:
		return 2
	case service.ResetYearlyFirst:
		return 3
	case service.ResetYearlyAnniversary:
		return 4
	default:
		panic("未知流量重置方式：" + string(m))
	}
}

// newPlan 返回套餐，流量的单位是 GB，没有提供的周期价格为 null。
func (h *Handler) newPlan(c *gin.Context, p *db.Plan) gin.H {
	out := gin.H{
		"id": p.ID, "group_id": p.GroupID, "name": p.Name, "tags": append([]string{}, p.Tags...), "content": h.Settings.Get().DescribePlan(p, httpx.RequestLanguage(c)),
		"transfer_enable": float64(p.TrafficLimit) / gib, "speed_limit": p.SpeedLimit, "device_limit": p.DeviceLimit, "capacity_limit": p.Capacity,
		"show": p.Visible, "sell": p.Sellable, "renew": p.Renewable, "reset_traffic_method": resetMethod(service.ResetMethod(p.ResetMethod)),
		"sort": p.Sort, "created_at": p.CreatedAt.Unix(), "updated_at": p.UpdatedAt.Unix(),
	}
	for name, period := range service.LegacyPeriods {
		out[name] = nil
		if price, ok := p.Prices[period]; ok {
			out[name] = price
		}
	}
	return out
}

// newOffer 返回展示给用户的套餐，不能购买的周期价格为 null。capacity_limit 是剩余名额，售罄时为文字。
func (h *Handler) newOffer(c *gin.Context, p *service.PlanOffer) gin.H {
	out := h.newPlan(c, &p.Plan)
	for name, period := range service.LegacyPeriods {
		if !p.Purchasable(period) {
			out[name] = nil
		}
	}
	out["capacity_limit"] = p.Remaining
	if p.Availability == service.PlanSoldOut {
		out["capacity_limit"] = httpx.RequestLanguage(c).Text("该套餐已售罄")
	}
	return out
}

// newOffers 只返回有周期可以购买的套餐。
func (h *Handler) newOffers(c *gin.Context, offers []service.PlanOffer, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	out := []gin.H{}
	for i := range offers {
		for period := range offers[i].Prices {
			if offers[i].Purchasable(period) {
				out = append(out, h.newOffer(c, &offers[i]))
				break
			}
		}
	}
	return out, nil
}

func (h *Handler) listPublicPlans(c *gin.Context, _ input) (any, error) {
	offers, err := h.Orders.PublicOffers(c.Request.Context())
	return h.newOffers(c, offers, err)
}

// listPlans 返回全部套餐，有参数 id 时只返回该套餐。
func (h *Handler) listPlans(c *gin.Context, in input) (any, error) {
	if in["id"] == "" {
		offers, err := h.Orders.Offers(c.Request.Context(), session.Current(c))
		return h.newOffers(c, offers, err)
	}
	id, err := httpx.ParseID(in["id"])
	if err != nil {
		return nil, err
	}
	offer, err := h.Orders.Offer(c.Request.Context(), session.Current(c), id)
	if err != nil {
		return nil, err
	}
	return h.newOffer(c, offer), nil
}

func (in input) order(coupon string) (service.OrderRequest, error) {
	id, err := httpx.ParseID(in["plan_id"])
	if err != nil {
		return service.OrderRequest{}, err
	}
	period, ok := service.LegacyPeriods[in["period"]]
	if !ok {
		return service.OrderRequest{}, httpx.Invalid("该套餐不提供所选周期")
	}
	return service.OrderRequest{PlanID: id, Period: period, CouponCode: coupon}, nil
}

func couponType(t service.CouponType) int {
	switch t {
	case service.CouponAmount:
		return 1
	case service.CouponPercent:
		return 2
	default:
		panic("未知优惠券类型：" + string(t))
	}
}

// checkCoupon 检查优惠券，没有参数 period 时能用于任一周期即可。
func (h *Handler) checkCoupon(c *gin.Context, in input) (any, error) {
	if in["code"] == "" {
		return nil, httpx.ErrBadRequest
	}
	user, ip := session.Current(c), c.ClientIP()
	var coupon *db.Coupon
	if in["period"] == "" {
		id, err := httpx.ParseID(in["plan_id"])
		if err != nil {
			return nil, err
		}
		if coupon, err = h.Orders.UsableCoupon(c.Request.Context(), user, ip, id, in["code"]); err != nil {
			return nil, err
		}
	} else {
		req, err := in.order(in["code"])
		if err != nil {
			return nil, err
		}
		quote, err := h.Orders.Preview(c.Request.Context(), user.ID, ip, req)
		if err != nil {
			return nil, err
		}
		coupon = quote.Coupon()
	}
	// 空表示不限
	var plans, periods []string
	for _, id := range coupon.PlanIds {
		plans = append(plans, strconv.FormatInt(id, 10))
	}
	for _, p := range coupon.Periods {
		periods = append(periods, periodName(p))
	}
	return gin.H{
		"id": coupon.ID, "code": coupon.Code, "name": coupon.Name, "type": couponType(service.CouponType(coupon.Type)), "value": coupon.Value,
		"limit_plan_ids": plans, "limit_period": periods, "started_at": httpx.Unix(coupon.StartsAt), "ended_at": httpx.Unix(coupon.EndsAt),
		"show": coupon.Enabled, "limit_use": coupon.MaxUses, "limit_use_with_user": coupon.MaxPerUser, "created_at": coupon.CreatedAt.Unix(), "updated_at": coupon.UpdatedAt.Unix(),
	}, nil
}

func (h *Handler) createOrder(c *gin.Context, in input) (any, error) {
	req, err := in.order(in["coupon_code"])
	if err != nil {
		return nil, err
	}
	no, err := h.Orders.CreateAtCurrentPrice(c.Request.Context(), session.Current(c).ID, c.ClientIP(), req)
	return no, err
}

// orderStatuses 的下标是 Xboard 的订单状态。
var orderStatuses = []billing.OrderStatus{billing.OrderPending, billing.OrderProcessing, billing.OrderCancelled, billing.OrderCompleted, billing.OrderSurplused}

// orderTypes 的下标加 1 是 Xboard 的订单类型。
var orderTypes = []billing.OrderType{billing.OrderNew, billing.OrderRenewal, billing.OrderChange, billing.OrderResetTraffic}

func (h *Handler) newOrder(c *gin.Context, o *db.Order, p *db.Plan) gin.H {
	return gin.H{
		"id": o.ID, "user_id": o.UserID, "coupon_id": o.CouponID, "trade_no": o.OrderNo, "plan_id": o.PlanID, "plan": h.newPlan(c, p), "payment_id": o.PaymentID, "payment": nil,
		"type": slices.Index(orderTypes, o.Type) + 1, "period": periodName(o.Period), "status": slices.Index(orderStatuses, o.Status),
		"total_amount": o.TotalAmount, "handling_amount": httpx.OrNull(o.HandlingAmount), "discount_amount": httpx.OrNull(o.CouponDiscount + o.UserDiscount),
		"surplus_amount": httpx.OrNull(o.SurplusAmount), "surplus_credit": httpx.OrNull(o.SurplusCredit), "balance_amount": httpx.OrNull(o.BalanceAmount),
		"created_at": o.CreatedAt.Unix(), "updated_at": o.UpdatedAt.Unix(), "paid_at": httpx.Unix(o.PaidAt),
	}
}

func (h *Handler) listOrders(c *gin.Context, in input) (any, error) {
	var status billing.OrderStatus
	if in["status"] != "" {
		i, err := in.int("status", 0)
		if err != nil || i < 0 || i >= int64(len(orderStatuses)) {
			return nil, httpx.Invalid("订单状态不正确")
		}
		status = orderStatuses[i]
	}
	rows, plans, err := h.Orders.UserOrdersWithPlans(c.Request.Context(), session.Current(c).ID, status, httpx.Page{Limit: maxRows})
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(rows))
	for i := range rows {
		out[i] = h.newOrder(c, &rows[i], plans[rows[i].PlanID])
	}
	return out, nil
}

func (h *Handler) getOrder(c *gin.Context, in input) (any, error) {
	o, err := h.Orders.UserOrder(c.Request.Context(), session.Current(c).ID, in["trade_no"])
	if err != nil {
		return nil, err
	}
	out := h.newOrder(c, &o.Order, &o.Plan)
	if o.PaymentName != "" {
		out["payment"] = gin.H{"id": o.PaymentID, "name": o.PaymentName}
	}
	out["try_out_plan_id"] = 0
	return out, nil
}

func (h *Handler) getOrderStatus(c *gin.Context, in input) (any, error) {
	o, err := h.Orders.ByNo(c.Request.Context(), session.Current(c).ID, in["trade_no"])
	if err != nil {
		return nil, err
	}
	return slices.Index(orderStatuses, o.Status), nil
}

func (h *Handler) cancelOrder(c *gin.Context, in input) (any, error) {
	return nil, h.Orders.CancelByNo(c.Request.Context(), session.Current(c).ID, in["trade_no"])
}

func (h *Handler) listPaymentMethods(c *gin.Context, _ input) (any, error) {
	methods, err := h.Payments.Available(c.Request.Context())
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(methods))
	for i, m := range methods {
		out[i] = gin.H{
			"id": m.ID, "name": m.Name, "payment": m.Payment.Gateway, "icon": httpx.OrNull(m.IconUrl), "handling_fee_fixed": m.FeeFixed,
			"handling_fee_percent": float64(m.FeeRate) / 100,
		}
	}
	return out, nil
}

// checkout 返回付款方式，type 为 0 时 data 是二维码内容，为 1 时是跳转地址，为 -1 时不需要付款。
func (h *Handler) checkout(c *gin.Context, in input) (any, error) {
	method, err := in.int("method", 0)
	if err != nil {
		return nil, err
	}
	out, err := h.Payments.CheckoutAtCurrentPrice(c.Request.Context(), session.Current(c).ID, in["trade_no"], method)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return raw{"type": -1, "data": true}, nil
	}
	switch out.Kind {
	case pay.QRCode:
		return raw{"type": 0, "data": out.Target}, nil
	case pay.Redirect:
		return raw{"type": 1, "data": out.Target}, nil
	default:
		panic("未知付款方式：" + string(out.Kind))
	}
}

func giftType(t service.GiftType) int {
	switch t {
	case service.GiftGeneral:
		return 1
	case service.GiftPlan:
		return 2
	case service.GiftMystery:
		return 3
	default:
		panic("未知礼品卡类型：" + string(t))
	}
}

func newReward(r billing.GiftReward, planDays *int32) gin.H {
	return gin.H{
		"balance": r.Balance, "transfer_enable": r.Traffic, "expire_days": r.Days, "device_limit": r.Devices, "reset_package": r.ResetTraffic,
		"plan_validity_days": planDays,
	}
}

// checkGiftCard 在不能兑换时返回错误，其中有具体的原因。
func (h *Handler) checkGiftCard(c *gin.Context, in input) (any, error) {
	o, err := h.GiftCards.Check(c.Request.Context(), session.Current(c).ID, c.ClientIP(), in["code"])
	if err != nil {
		return nil, err
	}
	t := &o.Template
	info := gin.H{
		"code": in["code"],
		"template": gin.H{
			"name": t.Name, "description": o.Describe(httpx.RequestLanguage(c)), "type": giftType(service.GiftType(t.Type)),
			"icon": httpx.OrNull(t.IconUrl), "background_image": httpx.OrNull(t.BackgroundUrl), "theme_color": httpx.OrNull(t.ThemeColor),
		},
	}
	if o.Plan != nil {
		info["plan_info"] = h.newPlan(c, o.Plan)
	}
	return gin.H{"code_info": info, "reward_preview": newReward(o.Reward, t.PlanDays), "can_redeem": true, "reason": nil}, nil
}

func (h *Handler) redeemGiftCard(c *gin.Context, in input) (any, error) {
	r, err := h.GiftCards.Redeem(c.Request.Context(), session.Current(c).ID, c.ClientIP(), in["code"])
	if err != nil {
		return nil, err
	}
	return gin.H{"message": "兑换成功", "rewards": newReward(r.Reward, r.PlanDays), "invite_rewards": nil, "template_name": r.Template.Name}, nil
}

func (h *Handler) listGiftHistory(c *gin.Context, in input) (any, error) {
	limit, err := in.int("per_page", 15)
	if err != nil {
		return nil, err
	}
	p, err := in.page("page", limit)
	if err != nil {
		return nil, err
	}
	rows, total, err := h.GiftCards.History(c.Request.Context(), session.Current(c).ID, p)
	if err != nil {
		return nil, err
	}
	items := make([]gin.H, len(rows))
	for i, r := range rows {
		u := &r.GiftCardUsage
		items[i] = gin.H{
			"id": u.ID, "code": "****" + r.Code[len(r.Code)-4:], "template_name": r.TemplateName, "rewards_given": newReward(u.Reward, u.PlanDays),
			"invite_rewards": nil, "multiplier_applied": 1 + float64(u.BonusPercent)/100, "created_at": u.CreatedAt.Unix(),
		}
	}
	return raw{"data": items, "pagination": gin.H{
		"current_page": p.Offset/p.Limit + 1, "last_page": max(1, (total+limit-1)/limit), "per_page": limit, "total": total,
	}}, nil
}
