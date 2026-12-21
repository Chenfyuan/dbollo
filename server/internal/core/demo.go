package core

import (
	"fmt"
	"strings"
	"time"
)

// SeedDemo fills an empty instance with a few sample apps so the console
// has something to show. It does nothing if any app already exists.
func (s *Service) SeedDemo(adminUser string) error {
	return s.DB.WithInitLock(func() error { return s.seedDemo(adminUser) })
}

func (s *Service) seedDemo(adminUser string) error {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM apps`).Scan(&n); err != nil || n > 0 {
		return err
	}
	admin, err := s.LoadUser(adminUser)
	if err != nil {
		return err
	}
	for _, u := range [][2]string{{"lihua", "李华"}, {"wangfang", "王芳"}} {
		if err := s.CreateUser(admin, u[0], u[1], "demo1234", false); err != nil {
			return err
		}
	}
	v := func(x string) *string { return &x }
	var firstErr error
	step := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("seed: %w", err)
		}
	}
	pub := func(sc Scope, title string, gray *GrayRules) {
		_, e := s.Publish(admin, sc, PublishInput{Title: title, Gray: gray})
		step(e)
	}

	// order-service: properties, secrets, schema, approval in PRO
	_, e := s.CreateApp(admin, App{ID: "order-service", Name: "订单服务", Description: "下单、支付回调与订单状态流转", ClientAuthMode: AuthWarn})
	step(e)
	step(s.SetMember(admin, "order-service", "lihua", RoleEditor))
	step(s.SetMember(admin, "order-service", "wangfang", RoleOwner))
	step(s.UpdateNamespace(admin, Namespace{App: "order-service", Name: "application", Description: "服务主配置",
		Schema: `{"type":"object","required":["server.port"],"properties":{"server.port":{"type":"integer","minimum":1,"maximum":65535},"order.timeout.minutes":{"type":"integer","minimum":5},"feature.coupon.enabled":{"type":"boolean"}}}`}))
	for _, env := range []string{"DEV", "FAT", "PRO"} {
		sc := Scope{"order-service", env, "default", "application"}
		host := map[string]string{"DEV": "mysql-dev.internal", "FAT": "mysql-fat.internal", "PRO": "mysql-prod-rw.internal"}[env]
		step(s.SetItem(admin, sc, ItemInput{Key: "server.port", Value: v("8080")}))
		step(s.SetItem(admin, sc, ItemInput{Key: "spring.datasource.url", Value: v("jdbc:mysql://" + host + ":3306/orders?useSSL=true"), Comment: "订单主库"}))
		step(s.SetItem(admin, sc, ItemInput{Key: "spring.datasource.username", Value: v("order_app")}))
		step(s.SetItem(admin, sc, ItemInput{Key: "spring.datasource.password", Value: v("Demo-" + env + "-p@ss"), Secret: true, Comment: "按季度轮换"}))
		step(s.SetItem(admin, sc, ItemInput{Key: "spring.datasource.hikari.maximum-pool-size", Value: v("20"), Comment: "连接池上限"}))
		step(s.SetItem(admin, sc, ItemInput{Key: "order.timeout.minutes", Value: v("30"), Comment: "未支付订单自动关闭"}))
		step(s.SetItem(admin, sc, ItemInput{Key: "feature.coupon.enabled", Value: v("true")}))
		step(s.SetItem(admin, sc, ItemInput{Key: "mq.topic.order-created", Value: v("order.created.v2")}))
		pub(sc, "初始化配置", nil)
	}
	dev := Scope{"order-service", "DEV", "default", "application"}
	step(s.SetItem(admin, dev, ItemInput{Key: "spring.datasource.hikari.maximum-pool-size", Value: v("40"), Comment: "连接池上限"}))
	pub(dev, "大促压测：连接池调到 40", nil)
	step(s.SetItem(admin, dev, ItemInput{Key: "order.timeout.minutes", Value: v("15"), Comment: "未支付订单自动关闭"}))
	pub(dev, "缩短未支付订单关闭时间", nil)
	step(s.SetItem(admin, dev, ItemInput{Key: "feature.split-shipment.enabled", Value: v("true"), Comment: "拆单发货"}))
	step(s.SetItem(admin, dev, ItemInput{Key: "order.timeout.minutes", Value: v("20"), Comment: "未支付订单自动关闭"}))
	step(s.DeleteItem(admin, dev, "mq.topic.order-created"))
	step(s.CreateNamespace(admin, Namespace{App: "order-service", Name: "risk-rules", Format: "yaml", Description: "风控阈值", RequireApproval: true}))
	rr := Scope{"order-service", "PRO", "default", "risk-rules"}
	step(s.SetItem(admin, rr, ItemInput{Value: v("limits:\n  maxAmountPerOrder: 50000\n  maxOrdersPerMinute: 5\nblacklist:\n  regions: []\n")}))
	// approval: admin authors, wangfang approves
	res, e := s.Publish(admin, rr, PublishInput{Title: "上线风控阈值"})
	step(e)
	if res != nil && res.Request != nil {
		wang, _ := s.LoadUser("wangfang")
		_, e = s.Approve(wang, res.Request.ID, ApproveInput{Comment: "已和风控同学确认"})
		step(e)
	}
	step(s.SetItem(admin, rr, ItemInput{Value: v("limits:\n  maxAmountPerOrder: 80000\n  maxOrdersPerMinute: 5\nblacklist:\n  regions: []\n")}))
	_, e = s.Publish(admin, rr, PublishInput{Title: "大促期间提高单笔限额", Comment: "12 月 20 日后恢复"})
	step(e)

	// payment-gateway: json with schema, cluster override
	_, e = s.CreateApp(admin, App{ID: "payment-gateway", Name: "支付网关", Description: "对接微信、支付宝和银联", ClientAuthMode: AuthEnforce})
	step(e)
	step(s.CreateNamespace(admin, Namespace{App: "payment-gateway", Name: "channels", Format: "json", Description: "支付渠道路由",
		Schema: `{"type":"object","required":["defaultChannel","timeoutMs"],"properties":{"defaultChannel":{"enum":["wechat","alipay","unionpay"]},"timeoutMs":{"type":"integer","minimum":500,"maximum":10000},"channels":{"type":"array"}}}`}))
	for _, env := range []string{"DEV", "PRO"} {
		sc := Scope{"payment-gateway", env, "default", "channels"}
		step(s.SetItem(admin, sc, ItemInput{Value: v("{\n  \"defaultChannel\": \"wechat\",\n  \"timeoutMs\": 3000,\n  \"channels\": [\n    { \"name\": \"wechat\", \"weight\": 60 },\n    { \"name\": \"alipay\", \"weight\": 40 }\n  ]\n}\n")}))
		pub(sc, "渠道配置", nil)
		ap := Scope{"payment-gateway", env, "default", "application"}
		step(s.SetItem(admin, ap, ItemInput{Key: "wechat.mch-id", Value: v("1900000109")}))
		step(s.SetItem(admin, ap, ItemInput{Key: "wechat.api-v3-key", Value: v("demo-key-" + env), Secret: true}))
		step(s.SetItem(admin, ap, ItemInput{Key: "callback.base-url", Value: v("https://pay." + map[string]string{"DEV": "dev.", "PRO": ""}[env] + "example.com")}))
		pub(ap, "初始化", nil)
	}
	step(s.CreateCluster(admin, "payment-gateway", "PRO", "shanghai"))
	sh := Scope{"payment-gateway", "PRO", "shanghai", "channels"}
	step(s.SetItem(admin, sh, ItemInput{Value: v("{\n  \"defaultChannel\": \"alipay\",\n  \"timeoutMs\": 2500,\n  \"channels\": [\n    { \"name\": \"alipay\", \"weight\": 70 },\n    { \"name\": \"wechat\", \"weight\": 30 }\n  ]\n}\n")}))
	pub(sh, "上海机房优先走支付宝", nil)

	// search-service: gray release in progress
	_, e = s.CreateApp(admin, App{ID: "search-service", Name: "商品搜索", Description: "搜索召回与排序", ClientAuthMode: AuthOff})
	step(e)
	step(s.SetMember(admin, "search-service", "lihua", RoleOwner))
	for _, env := range []string{"DEV", "PRO"} {
		sc := Scope{"search-service", env, "default", "application"}
		step(s.SetItem(admin, sc, ItemInput{Key: "ranking.model", Value: v("bm25"), Comment: "排序模型"}))
		step(s.SetItem(admin, sc, ItemInput{Key: "ranking.rerank.top-k", Value: v("100")}))
		step(s.SetItem(admin, sc, ItemInput{Key: "es.hosts", Value: v("es-" + env + "-1:9200,es-" + env + "-2:9200")}))
		pub(sc, "初始化", nil)
	}
	pro := Scope{"search-service", "PRO", "default", "application"}
	step(s.SetItem(admin, pro, ItemInput{Key: "ranking.model", Value: v("hybrid-v3"), Comment: "排序模型"}))
	step(s.SetItem(admin, pro, ItemInput{Key: "ranking.rerank.top-k", Value: v("200")}))
	pub(pro, "灰度新排序模型 hybrid-v3", &GrayRules{Percent: 20, Labels: []string{"canary"}})
	// a few simulated instances so the console has something to show
	for i := 1; i <= 10; i++ {
		ci := ClientInfo{ID: fmt.Sprintf("search-%02d", i), IP: fmt.Sprintf("10.20.3.%d", 10+i)}
		if i == 3 {
			ci.Labels = []string{"canary"}
		}
		_, _ = s.FetchConfig(pro, ci, false)
	}
	for i := 1; i <= 4; i++ {
		_, _ = s.FetchConfig(Scope{"order-service", "PRO", "default", "application"}, ClientInfo{ID: fmt.Sprintf("order-%d", i), IP: fmt.Sprintf("10.20.1.%d", 20+i), Labels: []string{"zone-a"}}, false)
	}
	// infra-common: a public namespace that other apps associate and override
	_, e = s.CreateApp(admin, App{ID: "infra-common", Name: "基础设施公共配置", Description: "Redis、MQ 等多个服务共用的连接参数", ClientAuthMode: AuthEnforce})
	step(e)
	step(s.SetMember(admin, "infra-common", "wangfang", RoleOwner))
	step(s.CreateNamespace(admin, Namespace{App: "infra-common", Name: "common.redis", Public: true, Description: "公共 Redis 连接参数，关联后可按应用覆盖"}))
	for _, env := range []string{"DEV", "PRO"} {
		sc := Scope{"infra-common", env, "default", "common.redis"}
		step(s.SetItem(admin, sc, ItemInput{Key: "redis.host", Value: v("redis-" + strings.ToLower(env) + ".internal")}))
		step(s.SetItem(admin, sc, ItemInput{Key: "redis.port", Value: v("6379")}))
		step(s.SetItem(admin, sc, ItemInput{Key: "redis.timeout.ms", Value: v("2000"), Comment: "命令超时"}))
		step(s.SetItem(admin, sc, ItemInput{Key: "redis.password", Value: v("Demo-redis-" + env), Secret: true}))
		pub(sc, "初始化公共 Redis 配置", nil)
	}
	for _, app := range []string{"order-service", "search-service"} {
		_, e = s.LinkNamespace(admin, app, LinkInput{App: "infra-common", Namespace: "common.redis"})
		step(e)
	}
	opro := Scope{"order-service", "PRO", "default", "common.redis"}
	step(s.SetItem(admin, opro, ItemInput{Key: "redis.timeout.ms", Value: v("500"), Comment: "下单链路要求快速失败"}))
	pub(opro, "订单服务覆盖 Redis 超时", nil)

	// release controls: PRO of order-service only ships in weekday windows,
	// with a freeze coming up and a release scheduled for tonight in DEV
	_, e = s.SetReleasePolicy(admin, "order-service", "PRO", ReleasePolicy{TZ: defaultTZ(), Windows: []Window{
		{Days: []int{1, 2, 3, 4}, Start: "10:00", End: "12:00"}, {Days: []int{1, 2, 3, 4}, Start: "14:00", End: "17:00"}}})
	step(e)
	now := s.now()
	_, e = s.CreateFreeze(admin, Freeze{App: "order-service", Env: "PRO", StartAt: now.Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339),
		EndAt: now.Add(9 * 24 * time.Hour).UTC().Format(time.RFC3339), Reason: "大促保障封版"})
	step(e)
	_, e = s.Publish(admin, dev, PublishInput{Title: "夜间上线拆单发货", ScheduleAt: now.Add(12 * time.Hour).UTC().Format(time.RFC3339)})
	step(e)
	return firstErr
}
