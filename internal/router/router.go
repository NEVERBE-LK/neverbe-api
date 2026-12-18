package router

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"server/internal/config"
	"server/internal/handler"
	"server/internal/middleware"
	"server/internal/repository"
	"server/internal/response"
	"server/internal/service"
	"server/internal/storage"
	"server/internal/vision"
)

// New builds the Gin engine with layered repositories -> services -> handlers and organized /api/v1 route groups.
func New(cfg config.Config, db *sql.DB, r2 *storage.R2Client) *gin.Engine {
	if cfg.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	_ = r.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	r.TrustedPlatform = gin.PlatformCloudflare
	r.Use(middleware.RequestID(), middleware.SlogAccessLogger(), middleware.SlogRecovery(), middleware.GeoRestrict(cfg))
	origins := cfg.AllowedOrigins
	if len(origins) == 0 {
		if cfg.IsProduction() {
			origins = config.ProductionAllowedOrigins()
		} else {
			origins = []string{"*"}
		}
	}
	allowAll := len(origins) == 1 && origins[0] == "*"
	r.Use(cors.New(cors.Config{
		AllowOrigins:     origins,
		CustomSchemas:    []string{"tauri://"},
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Accept", "Accept-Version", "Authorization", "Content-Length", "Content-MD5", "Content-Type", "Date", "X-CSRF-Token", "X-Requested-With", "X-Api-Version", "X-Guest-Id", middleware.RequestIDHeader},
		ExposeHeaders:    []string{"Retry-After", "X-RateLimit-Limit", "X-RateLimit-Remaining", middleware.RequestIDHeader},
		AllowCredentials: !allowAll,
		MaxAge:           24 * time.Hour,
	}))

	// Repositories
	var authRepo *repository.AuthRepository
	var notifRepo *repository.NotificationRepository
	var catalogRepo *repository.CatalogRepository
	var adminRepo *repository.AdminRepository
	var settingsRepo *repository.SettingsRepository
	var invRepo *repository.InventoryRepository
	var orderRepo *repository.OrderRepository
	var mktRepo *repository.MarketingRepository
	var finRepo *repository.FinanceRepository
	var analyticsRepo *repository.AnalyticsRepository
	if db != nil {
		authRepo = repository.NewAuthRepository(db)
		notifRepo = repository.NewNotificationRepository(db)
		catalogRepo = repository.NewCatalogRepository(db)
		adminRepo = repository.NewAdminRepository(db)
		settingsRepo = repository.NewSettingsRepository(db)
		invRepo = repository.NewInventoryRepository(db)
		orderRepo = repository.NewOrderRepository(db, cfg.EncryptionKey)
		mktRepo = repository.NewMarketingRepository(db, cfg.EncryptionKey)
		finRepo = repository.NewFinanceRepository(db)
		analyticsRepo = repository.NewAnalyticsRepository(db, cfg.EncryptionKey)
	}

	// Services
	msgSvc := service.NewMessagingService(cfg, settingsRepo)
	authSvc := service.NewAuthService(authRepo, cfg.JWTSecret, cfg.JWTTTL)
	notifSvc := service.NewNotificationService(notifRepo)
	catalogSvc := service.NewCatalogService(catalogRepo, r2)
	adminSvc := service.NewAdminService(adminRepo, settingsRepo, msgSvc)
	settingsSvc := service.NewSettingsService(settingsRepo, catalogRepo, r2)
	invSvc := service.NewInventoryService(invRepo)
	mktSvc := service.NewMarketingService(mktRepo, catalogRepo, r2)
	if !cfg.IsTesting() {
		catalogSvc.SetCacheTTL(20 * time.Second)
		settingsSvc.SetCacheTTL(60 * time.Second)
		mktSvc.SetCacheTTL(20 * time.Second)
	}
	posSvc := service.NewPOSService(orderRepo, invRepo, catalogRepo, settingsRepo, notifRepo, msgSvc, r2)
	posSvc.SetVisionIndex(vision.NewIndex(r2))
	posSvc.SetMarketingService(mktSvc)
	if db != nil && !strings.EqualFold(cfg.Env, "testing") {
		go func() {
			warmCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			posSvc.WarmVisionIndex(warmCtx)
		}()
	}
	orderSvc := service.NewOrderService(orderRepo, settingsRepo, notifRepo, msgSvc)
	finSvc := service.NewFinanceService(finRepo, r2)
	analyticsSvc := service.NewAnalyticsService(cfg, analyticsRepo, catalogRepo)
	ipgSvc := service.NewIPGService(cfg)
	fraudSvc := service.NewFraudService(orderRepo)
	webCheckoutSvc := service.NewWebCheckoutService(cfg, orderRepo, catalogRepo, settingsRepo, notifRepo, mktSvc, msgSvc, fraudSvc)

	// Handlers
	health := handler.NewHealthHandler(db)
	authHandler := handler.NewAuthHandler(authSvc)
	notifHandler := handler.NewNotificationHandler(notifSvc)
	erpMasterHandler := handler.NewERPMasterHandler(catalogSvc)
	erpAdminHandler := handler.NewERPAdminHandler(adminSvc)
	erpSettingsHandler := handler.NewERPSettingsHandler(settingsSvc)
	erpInvHandler := handler.NewERPInventoryHandler(invSvc)
	erpOrderHandler := handler.NewERPOrderHandler(orderSvc)
	erpMktHandler := handler.NewERPMarketingHandler(mktSvc)
	erpFinHandler := handler.NewERPFinanceHandler(finSvc)
	erpCommsHandler := handler.NewERPCommsHandler(webCheckoutSvc)
	erpAnalyticsHandler := handler.NewERPAnalyticsHandler(analyticsSvc)
	posHandler := handler.NewPOSHandler(posSvc)
	webCatalogHandler := handler.NewWebCatalogHandler(catalogSvc)
	webSettingsHandler := handler.NewWebSettingsHandler(settingsSvc)
	webMktHandler := handler.NewWebMarketingHandler(mktSvc)
	webCheckoutHandler := handler.NewWebCheckoutHandler(cfg, webCheckoutSvc, ipgSvc, fraudSvc, orderSvc)

	requireAuth := middleware.RequireAuth(cfg.JWTSecret, db)

	noOpMiddleware := func(c *gin.Context) { c.Next() }
	publicWebLimit := noOpMiddleware
	authRateLimit := noOpMiddleware
	sensitiveWriteLimit := noOpMiddleware
	if !cfg.RateLimitDisabled {
		publicWebLimit = middleware.NewRateLimiter(middleware.RateLimitConfig{
			Rate:               12,
			Burst:              60,
			MaxEntriesPerShard: 512,
			ShouldSkip: func(c *gin.Context) bool {
				switch c.FullPath() {
				case "/api/v1/web/ipg/payhere/notify",
					"/api/v1/web/ipg/koko/notify":
					return true
				default:
					return false
				}
			},
		}).Middleware()
		authRateLimit = middleware.NewRateLimiter(middleware.RateLimitConfig{
			Rate:               0.25,
			Burst:              10,
			MaxEntriesPerShard: 128,
			Message:            "Too many authentication attempts. Please wait a moment before trying again.",
		}).Middleware()
		sensitiveWriteLimit = middleware.NewRateLimiter(middleware.RateLimitConfig{
			Rate:               1,
			Burst:              20,
			MaxEntriesPerShard: 128,
			Message:            "Too many requests. Please slow down and try again shortly.",
		}).Middleware()
	}

	r.GET("/livez", health.Live)
	r.GET("/health", health.Check)

	v1 := r.Group("/api/v1")
	{
		v1.GET("/health", health.Check)

		registerAuthRoutes(v1, requireAuth, authRateLimit, authHandler)
		registerERPRoutes(v1, requireAuth, authRateLimit, db, authHandler, notifHandler, erpMasterHandler, erpAdminHandler, erpSettingsHandler, erpInvHandler, erpOrderHandler, erpMktHandler, erpFinHandler, erpCommsHandler, erpAnalyticsHandler)
		registerPOSRoutes(v1, requireAuth, db, authHandler, notifHandler, posHandler)
		registerWebRoutes(v1, publicWebLimit, authRateLimit, sensitiveWriteLimit, webCatalogHandler, webSettingsHandler, webMktHandler, webCheckoutHandler)
	}

	r.NoRoute(func(c *gin.Context) {
		response.Error(c, http.StatusNotFound, "Route not found", nil)
	})

	return r
}

func registerAuthRoutes(v1 *gin.RouterGroup, requireAuth, authRateLimit gin.HandlerFunc, authHandler *handler.AuthHandler) {
	authGroup := v1.Group("/auth")
	{
		authGroup.POST("/login", authRateLimit, authHandler.Login)
		authGroup.POST("/logout", authHandler.Logout)
		authGroup.GET("/me", requireAuth, authHandler.Me)
	}
}

func registerERPRoutes(
	v1 *gin.RouterGroup,
	requireAuth gin.HandlerFunc,
	authRateLimit gin.HandlerFunc,
	db *sql.DB,
	authHandler *handler.AuthHandler,
	notifHandler *handler.NotificationHandler,
	master *handler.ERPMasterHandler,
	admin *handler.ERPAdminHandler,
	settings *handler.ERPSettingsHandler,
	inv *handler.ERPInventoryHandler,
	orders *handler.ERPOrderHandler,
	mkt *handler.ERPMarketingHandler,
	fin *handler.ERPFinanceHandler,
	comms *handler.ERPCommsHandler,
	analytics *handler.ERPAnalyticsHandler,
) {
	// Unauthenticated password recovery endpoints for ERP staff
	erpReset := v1.Group("/erp/auth/reset-password")
	erpReset.Use(authRateLimit)
	{
		erpReset.POST("/request", admin.RequestPasswordReset)
		erpReset.POST("/verify-email", admin.VerifyPasswordResetEmail)
		erpReset.POST("/reset", admin.ResetPassword)
	}

	erpGroup := v1.Group("/erp")
	erpGroup.Use(requireAuth)
	{
		erpGroup.POST("/auth/verify", authHandler.VerifyCredentials)
		erpGroup.GET("/notifications", notifHandler.ListERPNotifications)
		erpGroup.PATCH("/notifications", notifHandler.MarkERPNotificationsRead)
		erpGroup.DELETE("/notifications", notifHandler.DeleteERPNotifications)
		erpGroup.DELETE("/notifications/:id", notifHandler.DeleteERPNotifications)
		erpGroup.POST("/notifications/send-manual", middleware.RequirePermission(db, "send_custom_notifications"), comms.SendManualNotification)
		erpGroup.POST("/notifications/subscribe", middleware.RequirePermission(db, "view_communications"), comms.SubscribeAlerts)
		erpGroup.GET("/communications", middleware.RequirePermission(db, "view_communications"), comms.ListCommunications)
		erpGroup.POST("/communications", middleware.RequirePermission(db, "send_custom_notifications"), comms.SendCustomCommunication)

		// Users & Roles
		users := erpGroup.Group("/users")
		{
			users.GET("", middleware.RequireAnyPermission(db, "view_users", "manage_users"), admin.ListUsers)
			users.POST("", middleware.RequireAnyPermission(db, "create_users", "manage_users"), admin.CreateUser)
			users.PUT("/:userId", middleware.RequireAnyPermission(db, "update_users", "manage_users"), admin.UpdateUser)
			users.DELETE("/:userId", middleware.RequireAnyPermission(db, "delete_users", "manage_users"), admin.DeleteUser)

			roles := users.Group("/roles", middleware.RequirePermission(db, "manage_roles"))
			{
				roles.GET("", admin.ListRoles)
				roles.POST("", admin.CreateRole)
				roles.GET("/:id", admin.GetRole)
				roles.PUT("/:id", admin.UpdateRole)
				roles.DELETE("/:id", admin.DeleteRole)
			}
		}

		// Spammers / Blacklist
		spammers := erpGroup.Group("/spammers")
		{
			spammers.GET("/check", admin.CheckSpammer)
			spammers.GET("", middleware.RequirePermission(db, "manage_spammers"), admin.ListSpammers)
			spammers.POST("", middleware.RequirePermission(db, "manage_spammers"), admin.CreateSpammer)
			spammers.DELETE("/:id", middleware.RequirePermission(db, "manage_spammers"), admin.DeleteSpammer)
		}

		// Master Catalog
		masterDataPerm := middleware.RequirePermission(db, "view_master_data")
		masterGroup := erpGroup.Group("/master")
		{
			brands := masterGroup.Group("/brands", masterDataPerm)
			{
				brands.GET("", master.ListBrands)
				brands.POST("", master.CreateBrand)
				brands.GET("/dropdown", master.BrandDropdown)
				brands.GET("/:brandId", master.GetBrand)
				brands.PUT("/:brandId", master.UpdateBrand)
				brands.DELETE("/:brandId", master.DeleteBrand)
			}

			categories := masterGroup.Group("/categories", masterDataPerm)
			{
				categories.GET("", master.ListCategories)
				categories.POST("", master.CreateCategory)
				categories.GET("/dropdown", master.CategoryDropdown)
				categories.GET("/:categoryId", master.GetCategory)
				categories.PUT("/:categoryId", master.UpdateCategory)
				categories.DELETE("/:categoryId", master.DeleteCategory)
			}

			sizes := masterGroup.Group("/sizes", masterDataPerm)
			{
				sizes.GET("", master.ListSizes)
				sizes.POST("", master.CreateSize)
				sizes.GET("/dropdown", master.SizeDropdown)
				sizes.GET("/:sizeId", master.GetSize)
				sizes.PUT("/:sizeId", master.UpdateSize)
				sizes.DELETE("/:sizeId", master.DeleteSize)
			}

			stocks := masterGroup.Group("/stocks", masterDataPerm)
			{
				stocks.GET("", master.ListStocks)
				stocks.POST("", master.CreateStock)
				stocks.GET("/dropdown", master.StockDropdown)
				stocks.PUT("/:stockId", master.UpdateStock)
				stocks.DELETE("/:stockId", master.DeleteStock)
			}

			products := masterGroup.Group("/products", masterDataPerm)
			{
				products.GET("", master.ListProducts)
				products.POST("", master.CreateProduct)
				products.GET("/dropdown", master.ProductDropdown)
				products.GET("/popular", master.PopularProducts)
				products.GET("/:productId", master.GetProduct)
				products.PUT("/:productId", master.UpdateProduct)
				products.DELETE("/:productId", master.DeleteProduct)
				products.POST("/:productId/variants", master.AddVariant)
				products.GET("/:productId/variants/dropdown", master.VariantsDropdown)
				products.PUT("/:productId/variants/:variantId", master.UpdateVariant)
				products.DELETE("/:productId/variants/:variantId", master.DeleteVariant)
			}

			combos := masterGroup.Group("/combos")
			{
				combos.GET("", middleware.RequirePermission(db, "view_combos"), mkt.ListCombos)
				combos.POST("", middleware.RequirePermission(db, "create_combos"), mkt.CreateCombo)
				combos.GET("/:id", middleware.RequirePermission(db, "view_combos"), mkt.GetCombo)
				combos.PUT("/:id", middleware.RequirePermission(db, "update_combos"), mkt.UpdateCombo)
				combos.DELETE("/:id", middleware.RequirePermission(db, "delete_combos"), mkt.DeleteCombo)
			}

			coupons := masterGroup.Group("/coupons")
			{
				coupons.GET("", middleware.RequirePermission(db, "view_coupons"), mkt.ListCoupons)
				coupons.POST("", middleware.RequirePermission(db, "create_coupons"), mkt.CreateCoupon)
				coupons.POST("/validate", middleware.RequirePermission(db, "view_coupons"), mkt.ValidateCoupon)
				coupons.GET("/:id", middleware.RequirePermission(db, "view_coupons"), mkt.GetCoupon)
				coupons.PUT("/:id", middleware.RequirePermission(db, "update_coupons"), mkt.UpdateCoupon)
				coupons.DELETE("/:id", middleware.RequirePermission(db, "delete_coupons"), mkt.DeleteCoupon)
			}

			promotions := masterGroup.Group("/promotions")
			{
				promotions.GET("", middleware.RequirePermission(db, "view_promotions"), mkt.ListPromotions)
				promotions.POST("", middleware.RequirePermission(db, "create_promotions"), mkt.CreatePromotion)
				promotions.GET("/:id", middleware.RequirePermission(db, "view_promotions"), mkt.GetPromotion)
				promotions.PUT("/:id", middleware.RequirePermission(db, "update_promotions"), mkt.UpdatePromotion)
				promotions.DELETE("/:id", middleware.RequirePermission(db, "delete_promotions"), mkt.DeletePromotion)
			}
		}

		// ERP Orders, Lifecycle Actions, Returns, Credit Notes & Exchanges
		ordersGroup := erpGroup.Group("/orders")
		{
			ordersGroup.GET("", middleware.RequirePermission(db, "view_orders"), orders.ListOrders)
			ordersGroup.POST("", middleware.RequirePermission(db, "create_orders"), orders.CreateOrder)
			ordersGroup.GET("/customer-risk-history", middleware.RequirePermission(db, "view_orders"), orders.CustomerRiskHistoryGet)
			ordersGroup.POST("/customer-risk-history", middleware.RequirePermission(db, "view_orders"), orders.CustomerRiskHistoryPost)
			ordersGroup.GET("/:orderId", middleware.RequirePermission(db, "view_orders"), orders.GetOrder)
			ordersGroup.PUT("/:orderId", middleware.RequirePermission(db, "update_orders"), orders.UpdateOrder)
			ordersGroup.PATCH("/:orderId/customer", middleware.RequirePermission(db, "update_orders"), orders.UpdateOrderCustomer)
			ordersGroup.PATCH("/:orderId/items", middleware.RequirePermission(db, "update_orders"), orders.UpdateOrderItems)
			ordersGroup.GET("/:orderId/tracking", middleware.RequirePermission(db, "view_orders"), orders.GetOrderTracking)
			ordersGroup.PATCH("/:orderId/tracking", middleware.RequirePermission(db, "update_orders"), orders.UpdateOrderTracking)

			// Explicit industry-standard lifecycle endpoints
			ordersGroup.POST("/:orderId/confirm", middleware.RequirePermission(db, "update_orders"), orders.ConfirmOrder)
			ordersGroup.POST("/:orderId/ship", middleware.RequirePermission(db, "update_orders"), orders.ShipOrder)
			ordersGroup.POST("/:orderId/deliver", middleware.RequirePermission(db, "update_orders"), orders.DeliverOrder)
			ordersGroup.POST("/:orderId/complete", middleware.RequirePermission(db, "update_orders"), orders.CompleteOrder)
			ordersGroup.POST("/:orderId/payments", middleware.RequirePermission(db, "update_orders"), orders.RecordPayment)
			ordersGroup.POST("/:orderId/cancel", middleware.RequirePermission(db, "update_orders"), orders.CancelOrder)
			ordersGroup.POST("/:orderId/returns", middleware.RequirePermission(db, "update_orders"), orders.ProcessReturn)
			ordersGroup.POST("/:orderId/exchanges", middleware.RequirePermission(db, "update_orders"), orders.ProcessExchange)
			ordersGroup.GET("/:orderId/returns", middleware.RequirePermission(db, "view_orders"), orders.ListOrderReturns)
			ordersGroup.GET("/:orderId/credit-notes", middleware.RequirePermission(db, "view_orders"), orders.ListOrderCreditNotes)
			ordersGroup.GET("/:orderId/returnable", middleware.RequirePermission(db, "view_orders"), orders.GetReturnableSummary)

			ordersGroup.GET("/:orderId/exchanges", middleware.RequirePermission(db, "view_orders"), orders.ListOrderExchanges)
			ordersGroup.GET("/:orderId/notifications", middleware.RequirePermission(db, "view_communications"), comms.ListOrderNotifications)
			ordersGroup.POST("/:orderId/notifications", middleware.RequirePermission(db, "send_custom_notifications"), comms.SendOrderNotification)
		}

		// ERP Finance (Bank Accounts, Expense Categories, Payment Methods, Petty Cash, Supplier Invoices, Dashboard)
		finGroup := erpGroup.Group("/finance")
		{
			finGroup.GET("/dashboard", middleware.RequirePermission(db, "view_finance"), fin.GetDashboard)

			bankAccounts := finGroup.Group("/bank-accounts")
			{
				bankAccounts.GET("", middleware.RequirePermission(db, "view_bank_accounts"), fin.ListBankAccounts)
				bankAccounts.POST("", middleware.RequirePermission(db, "manage_bank_accounts"), fin.CreateBankAccount)
				bankAccounts.GET("/:id", middleware.RequirePermission(db, "view_bank_accounts"), fin.GetBankAccount)
				bankAccounts.PUT("/:id", middleware.RequirePermission(db, "manage_bank_accounts"), fin.UpdateBankAccount)
				bankAccounts.DELETE("/:id", middleware.RequirePermission(db, "manage_bank_accounts"), fin.DeleteBankAccount)
			}

			expCats := finGroup.Group("/expense-categories")
			{
				expCats.GET("", middleware.RequirePermission(db, "view_expense_categories"), fin.ListExpenseCategories)
				expCats.POST("", middleware.RequirePermission(db, "manage_expense_categories"), fin.CreateExpenseCategory)
				expCats.GET("/:id", middleware.RequirePermission(db, "view_expense_categories"), fin.GetExpenseCategory)
				expCats.PUT("/:id", middleware.RequirePermission(db, "manage_expense_categories"), fin.UpdateExpenseCategory)
				expCats.DELETE("/:id", middleware.RequirePermission(db, "manage_expense_categories"), fin.DeleteExpenseCategory)
			}

			payMethods := finGroup.Group("/payment-methods")
			{
				payMethods.GET("", middleware.RequirePermission(db, "view_payment_methods"), fin.ListPaymentMethods)
				payMethods.POST("", middleware.RequirePermission(db, "manage_payment_methods"), fin.CreatePaymentMethod)
				payMethods.PUT("/:id", middleware.RequirePermission(db, "manage_payment_methods"), fin.UpdatePaymentMethod)
				payMethods.DELETE("/:id", middleware.RequirePermission(db, "manage_payment_methods"), fin.DeletePaymentMethod)
			}

			pettyCash := finGroup.Group("/petty-cash")
			{
				pettyCash.GET("", middleware.RequirePermission(db, "view_petty_cash"), fin.ListPettyCash)
				pettyCash.POST("", middleware.RequirePermission(db, "create_petty_cash"), fin.CreatePettyCash)
				pettyCash.GET("/:id", middleware.RequirePermission(db, "view_petty_cash"), fin.GetPettyCash)
				pettyCash.PUT("/:id", middleware.RequirePermission(db, "update_petty_cash"), fin.UpdatePettyCash)
				pettyCash.DELETE("/:id", middleware.RequirePermission(db, "delete_petty_cash"), fin.DeletePettyCash)
			}

			invoices := finGroup.Group("/supplier-invoices")
			{
				invoices.GET("", middleware.RequirePermission(db, "view_supplier_invoices"), fin.ListSupplierInvoices)
				invoices.POST("", middleware.RequirePermission(db, "create_supplier_invoices"), fin.CreateSupplierInvoice)
				invoices.GET("/:id", middleware.RequirePermission(db, "view_supplier_invoices"), fin.GetSupplierInvoice)
				invoices.PUT("/:id", middleware.RequireAnyPermission(db, "create_supplier_invoices", "update_supplier_invoices"), fin.UpdateSupplierInvoice)
				invoices.DELETE("/:id", middleware.RequireAnyPermission(db, "create_supplier_invoices", "update_supplier_invoices"), fin.DeleteSupplierInvoice)
				invoices.POST("/:id/payment", middleware.RequireAnyPermission(db, "create_supplier_invoices", "update_supplier_invoices"), fin.RecordInvoicePayment)
			}
		}

		// Procurement & Shipping Rules
		procurement := erpGroup.Group("/procurement")
		{
			suppliers := procurement.Group("/suppliers")
			{
				suppliers.GET("", middleware.RequirePermission(db, "view_suppliers"), inv.ListSuppliers)
				suppliers.POST("", middleware.RequirePermission(db, "create_suppliers"), inv.CreateSupplier)
				suppliers.GET("/:id", middleware.RequirePermission(db, "view_suppliers"), inv.GetSupplier)
				suppliers.PUT("/:id", middleware.RequirePermission(db, "update_suppliers"), inv.UpdateSupplier)
				suppliers.DELETE("/:id", middleware.RequirePermission(db, "delete_suppliers"), inv.DeleteSupplier)
			}

			posOrders := procurement.Group("/purchase-orders")
			{
				posOrders.GET("", middleware.RequirePermission(db, "view_purchase_orders"), inv.ListPurchaseOrders)
				posOrders.POST("", middleware.RequirePermission(db, "create_purchase_orders"), inv.CreatePurchaseOrder)
				posOrders.GET("/:id", middleware.RequirePermission(db, "view_purchase_orders"), inv.GetPurchaseOrder)
				posOrders.PUT("/:id", middleware.RequireAnyPermission(db, "create_purchase_orders", "update_purchase_orders"), inv.UpdatePurchaseOrder)
				posOrders.PATCH("/:id", middleware.RequireAnyPermission(db, "approve_po", "update_purchase_orders", "create_purchase_orders"), inv.PatchPurchaseOrder)
				posOrders.DELETE("/:id", middleware.RequireAnyPermission(db, "view_purchase_orders", "delete_purchase_orders"), inv.DeletePurchaseOrder)
			}

			shipping := procurement.Group("/shipping-rules")
			{
				shipping.GET("", middleware.RequirePermission(db, "view_shipping"), settings.ListShippingRules)
				shipping.POST("", middleware.RequirePermission(db, "update_shipping"), settings.CreateShippingRule)
				shipping.PUT("/:id", middleware.RequirePermission(db, "update_shipping"), settings.UpdateShippingRule)
				shipping.DELETE("/:id", middleware.RequirePermission(db, "update_shipping"), settings.DeleteShippingRule)
			}
		}

		// Stock Inventory, GRN & Adjustments
		inventoryGroup := erpGroup.Group("/inventory")
		{
			inventoryGroup.GET("", middleware.RequirePermission(db, "view_inventory"), inv.ListInventory)
			inventoryGroup.POST("", middleware.RequirePermission(db, "update_inventory"), inv.AddInventory)
			inventoryGroup.GET("/check-quantity", middleware.RequirePermission(db, "view_inventory"), inv.CheckQuantity)

			grns := inventoryGroup.Group("/grn")
			{
				grns.GET("", middleware.RequirePermission(db, "view_grn"), inv.ListGRNs)
				grns.POST("", middleware.RequirePermission(db, "create_grn"), inv.CreateGRN)
				grns.GET("/:id", middleware.RequirePermission(db, "view_grn"), inv.GetGRN)
				grns.PATCH("/:id", middleware.RequireAnyPermission(db, "approve_grn", "create_grn"), inv.UpdateGRNStatus)
				grns.PATCH("/:id/status", middleware.RequireAnyPermission(db, "approve_grn", "create_grn"), inv.UpdateGRNStatus)
			}

			adjustments := inventoryGroup.Group("/adjustments")
			{
				adjustments.GET("", middleware.RequirePermission(db, "view_adjustments"), inv.ListAdjustments)
				adjustments.POST("", middleware.RequireAnyPermission(db, "update_inventory", "create_adjustments"), inv.CreateAdjustment)
				adjustments.GET("/:id", middleware.RequirePermission(db, "view_adjustments"), inv.GetAdjustment)
				adjustments.DELETE("/:id", middleware.RequireAnyPermission(db, "update_inventory", "create_adjustments", "approve_adjustments"), inv.DeleteAdjustment)
				adjustments.PUT("/:id/status", middleware.RequireAnyPermission(db, "approve_adjustments", "update_inventory"), inv.UpdateAdjustmentStatus)
				adjustments.PATCH("/:id/status", middleware.RequireAnyPermission(db, "approve_adjustments", "update_inventory"), inv.UpdateAdjustmentStatus)
			}

			inventoryGroup.PUT("/:inventoryId", middleware.RequirePermission(db, "update_inventory"), inv.UpdateInventoryQuantity)
		}

		// ERP, Tax, and E-com Web Settings
		settingsGroup := erpGroup.Group("/settings")
		{
			settingsGroup.GET("/erp", middleware.RequirePermission(db, "view_settings"), settings.GetERPSettings)
			settingsGroup.PUT("/erp", middleware.RequirePermission(db, "update_settings"), settings.UpdateERPSettings)

			settingsGroup.GET("/tax", middleware.RequirePermission(db, "view_tax_settings"), settings.GetTaxSettings)
			settingsGroup.PUT("/tax", middleware.RequirePermission(db, "update_tax_settings"), settings.UpdateTaxSettings)

			ecomWeb := settingsGroup.Group("/ecom-web")
			{
				ecomWeb.GET("/media", middleware.RequirePermission(db, "view_website"), settings.ListStorefrontMedia)
				ecomWeb.POST("/media", middleware.RequirePermission(db, "update_website"), settings.CreateStorefrontMedia)
				ecomWeb.PUT("/media/:mediaId", middleware.RequirePermission(db, "update_website"), settings.UpdateStorefrontMedia)
				ecomWeb.DELETE("/media/:mediaId", middleware.RequirePermission(db, "update_website"), settings.DeleteStorefrontMedia)
				ecomWeb.GET("/navigation", middleware.RequirePermission(db, "view_website"), settings.GetNavigation)
				ecomWeb.POST("/navigation", middleware.RequirePermission(db, "update_website"), settings.SaveNavigation)
				ecomWeb.GET("/promotions", middleware.RequirePermission(db, "view_promotions"), mkt.ListEcomPromotions)
				ecomWeb.POST("/promotions", middleware.RequirePermission(db, "create_promotions"), mkt.CreateEcomPromotion)
				ecomWeb.DELETE("/promotions/:id", middleware.RequirePermission(db, "delete_promotions"), mkt.DeletePromotion)
			}
		}

		// ERP Dashboard
		dashGroup := erpGroup.Group("/dashboard")
		dashGroup.Use(middleware.RequirePermission(db, "view_dashboard"))
		{
			dashGroup.GET("/summary", analytics.GetDashboardSummary)
			dashGroup.GET("/daily", analytics.GetDailyOverview)
			dashGroup.GET("/monthly-comparison", analytics.GetMonthlyComparison)
			dashGroup.GET("/order-status", analytics.GetOrderStatusDistribution)
			dashGroup.GET("/profit-margins", analytics.GetProfitMargins)
			dashGroup.GET("/revenue-by-category", analytics.GetRevenueByCategory)
			dashGroup.GET("/sales", analytics.GetYearlySales)
			dashGroup.GET("/popular-items", analytics.GetPopularItems)
			dashGroup.GET("/low-stock", analytics.GetLowStockAlerts)
			dashGroup.GET("/recent-orders", analytics.GetRecentOrders)
		}

		// ERP AI Helpers (Gemini)
		aiGroup := erpGroup.Group("/ai")
		aiGroup.Use(middleware.RequirePermission(db, "view_dashboard"))
		{
			aiGroup.POST("/generate-description", analytics.GenerateDescription)
			aiGroup.POST("/suggest-attributes", analytics.SuggestAttributes)
		}

		// ERP Reports
		reportsGroup := erpGroup.Group("/reports")
		reportsGroup.Use(middleware.RequirePermission(db, "view_reports"))
		{
			reportsGroup.GET("/pnl", analytics.GetProfitLossStatement)
			reportsGroup.GET("/sales/daily-summary", analytics.GetDailySalesSummary)
			reportsGroup.GET("/cashflow", analytics.GetCashFlowReport)
			reportsGroup.GET("/item-movement", analytics.GetItemMovementReport)
			reportsGroup.GET("/expenses", analytics.GetExpenseReport)
			reportsGroup.GET("/inventory-valuation", analytics.GetInventoryValuationReport)
		}
	}
}

func registerPOSRoutes(
	v1 *gin.RouterGroup,
	requireAuth gin.HandlerFunc,
	db *sql.DB,
	authHandler *handler.AuthHandler,
	notifHandler *handler.NotificationHandler,
	pos *handler.POSHandler,
) {
	posGroup := v1.Group("/pos")
	posGroup.Use(requireAuth)
	{
		posGroup.POST("/auth/verify", authHandler.VerifyCredentials)
		posGroup.GET("/stocks", middleware.RequirePermission(db, "access_pos"), pos.GetStocks)
		posGroup.GET("/products", middleware.RequirePermission(db, "access_pos"), pos.GetProducts)
		posGroup.POST("/products/image-search", middleware.RequirePermission(db, "access_pos"), pos.SearchProductsByImage)
		posGroup.GET("/inventory", middleware.RequirePermission(db, "view_pos_inventory"), pos.GetInventory)
		posGroup.GET("/payment-methods", middleware.RequirePermission(db, "access_pos"), pos.GetPaymentMethods)
		posGroup.GET("/promotions", middleware.RequirePermission(db, "access_pos"), pos.GetActivePromotions)

		posGroup.GET("/cart", middleware.RequirePermission(db, "manage_pos_cart"), pos.GetCart)
		posGroup.POST("/cart", middleware.RequirePermission(db, "manage_pos_cart"), pos.AddToCart)
		posGroup.PUT("/cart", middleware.RequirePermission(db, "manage_pos_cart"), pos.UpdateCart)
		posGroup.DELETE("/cart", middleware.RequirePermission(db, "manage_pos_cart"), pos.DeleteFromCart)

		posGroup.GET("/orders", middleware.RequirePermission(db, "view_pos_orders"), pos.ListOrders)
		posGroup.POST("/orders", middleware.RequirePermission(db, "create_pos_orders"), pos.CreateOrder)
		posGroup.GET("/orders/processing-count", notifHandler.ProcessingOrdersCount)
		posGroup.GET("/orders/today-count", middleware.RequirePermission(db, "access_pos"), pos.TodayOrdersCount)
		posGroup.GET("/orders/:orderId", middleware.RequirePermission(db, "view_pos_orders"), pos.GetOrder)
		posGroup.POST("/orders/:orderId/return", middleware.RequireAnyPermission(db, "process_pos_exchange", "update_orders"), pos.ProcessReturn)
		posGroup.POST("/orders/:orderId/void", middleware.RequireAnyPermission(db, "process_pos_exchange", "update_orders"), pos.VoidOrder)

		posGroup.GET("/exchange", middleware.RequirePermission(db, "process_pos_exchange"), pos.GetExchange)
		posGroup.POST("/exchange", middleware.RequirePermission(db, "process_pos_exchange"), pos.ProcessExchange)
		posGroup.GET("/exchange/:exchangeId", middleware.RequirePermission(db, "view_pos_exchanges"), pos.GetExchangeByID)

		posGroup.POST("/ebill", pos.SendEBillSMS)

		posGroup.GET("/petty-cash", middleware.RequireAnyPermission(db, "view_pos_pretty_cash", "view_pos_petty_cash", "view_petty_cash"), pos.ListPettyCash)
		posGroup.POST("/petty-cash", middleware.RequireAnyPermission(db, "create_pos_pretty_cash", "create_pos_petty_cash", "create_petty_cash"), pos.CreatePettyCash)
		posGroup.GET("/petty-cash/categories", middleware.RequirePermission(db, "access_pos"), pos.GetPettyCashCategories)
	}
}

func registerWebRoutes(
	v1 *gin.RouterGroup,
	publicWebLimit gin.HandlerFunc,
	authRateLimit gin.HandlerFunc,
	sensitiveWriteLimit gin.HandlerFunc,
	catalog *handler.WebCatalogHandler,
	webSettings *handler.WebSettingsHandler,
	webMkt *handler.WebMarketingHandler,
	checkout *handler.WebCheckoutHandler,
) {
	webGroup := v1.Group("/web")
	webGroup.Use(publicWebLimit)
	{
		catalogReadCache := middleware.PublicCacheControl(30*time.Second, 120*time.Second, 300*time.Second)
		refReadCache := middleware.PublicCacheControl(60*time.Second, 300*time.Second, 600*time.Second)
		noStore := middleware.NoStore()

		webGroup.GET("/brands", refReadCache, catalog.ListBrands)
		webGroup.GET("/brands/dropdown", refReadCache, catalog.BrandDropdown)
		webGroup.GET("/categories/dropdown", refReadCache, catalog.CategoryDropdown)
		webGroup.GET("/sizes/dropdown", refReadCache, catalog.SizeDropdown)

		webGroup.GET("/products", catalogReadCache, catalog.ListProducts)
		webGroup.GET("/products/new", catalogReadCache, catalog.ListNewArrivals)
		webGroup.GET("/products/deals", catalogReadCache, catalog.ListDeals)
		webGroup.GET("/products/hot", catalogReadCache, catalog.ListHotProducts)
		webGroup.GET("/products/search", catalogReadCache, catalog.SearchProducts)
		webGroup.GET("/products/:itemId", catalogReadCache, catalog.GetProduct)
		webGroup.GET("/products/:itemId/similar", catalogReadCache, catalog.GetSimilarProducts)

		webGroup.GET("/inventory", noStore, catalog.GetInventoryStock)
		webGroup.GET("/inventory/batch", noStore, catalog.GetBatchInventoryStock)

		webGroup.GET("/combos", catalogReadCache, webMkt.ListCombos)
		webGroup.GET("/combos/:id", catalogReadCache, webMkt.GetCombo)
		webGroup.GET("/coupons", catalogReadCache, webMkt.ListCoupons)
		webGroup.POST("/coupons/validate", sensitiveWriteLimit, webMkt.ValidateCoupon)
		webGroup.GET("/promotions", catalogReadCache, webMkt.ListPromotions)

		webGroup.GET("/payment-methods", catalogReadCache, checkout.ListPaymentMethods)
		webGroup.POST("/fraud-check", sensitiveWriteLimit, checkout.FraudCheck)
		webGroup.POST("/otp", authRateLimit, checkout.SendOTP)
		webGroup.POST("/otp/verify", authRateLimit, checkout.VerifyOTP)

		webGroup.GET("/orders", noStore, checkout.ListUserOrders)
		webGroup.POST("/orders", sensitiveWriteLimit, checkout.CreateOrder)
		webGroup.GET("/orders/generate-id", noStore, sensitiveWriteLimit, checkout.GenerateOrderID)
		webGroup.GET("/orders/:orderId", noStore, checkout.GetOrder)
		webGroup.GET("/orders/:orderId/prepaid-status", noStore, checkout.GetOrderPrepaidStatus)
		webGroup.GET("/orders/:orderId/tracking", noStore, checkout.GetOrderTracking)
		webGroup.GET("/orders/:orderId/cod/notifications", noStore, checkout.TriggerCODNotifications)

		webGroup.POST("/ipg/payhere/initiate", sensitiveWriteLimit, checkout.PayHereInitiate)
		webGroup.POST("/ipg/payhere/initiate-shipping-prepaid", sensitiveWriteLimit, checkout.PayHereInitiate)
		webGroup.POST("/ipg/payhere/notify", checkout.PayHereNotify)
		webGroup.POST("/ipg/koko/initiate", sensitiveWriteLimit, checkout.KokoInitiate)
		webGroup.POST("/ipg/koko/notify", checkout.KokoNotify)
		webGroup.POST("/ipg/koko/verify", sensitiveWriteLimit, checkout.KokoVerify)

		webGroup.GET("/customers/addresses", noStore, checkout.CustomerAddressesGet)
		webGroup.POST("/customers/addresses", checkout.CustomerAddressesPost)
		webGroup.GET("/customers/autofill", noStore, checkout.CustomerAutofill)

		webGroup.GET("/storefront-media", refReadCache, webSettings.ListStorefrontMedia)
		webGroup.GET("/config/navigation", refReadCache, webSettings.GetNavigation)
		webGroup.GET("/settings", refReadCache, webSettings.GetSettings)
		webGroup.POST("/shipping/calculate", webSettings.CalculateShipping)
	}
}
