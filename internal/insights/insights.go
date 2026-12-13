// Package insights owns web analytics, the tracker script, the public
// analytics pages, and the link shortener.
//
// The tracker wire format (`/data.js`, `POST /api/receive`) matches
// ShadowArcanist's Beacon (MIT), so an existing snippet keeps working.
// Visitor ids are a monthly keyed hash of the client address and user
// agent, as Umami does. The address is never stored.
package insights

import (
	"github.com/coollabsio/owlee/internal/app"
)

type service struct{ a *app.App }

// Register adds the routes of this package and sets a.Hooks.HostRedirect.
func Register(r *app.Routes, a *app.App) {
	s := &service{a: a}
	r.Product(app.ProductInsights, "GET /sites", s.listSites)
	r.Product(app.ProductInsights, "POST /sites", s.createSite)
	r.Product(app.ProductInsights, "GET /sites/{id}", s.getSite)
	r.Product(app.ProductInsights, "PUT /sites/{id}", s.updateSite)
	r.Product(app.ProductInsights, "DELETE /sites/{id}", s.deleteSite)
	r.ProductAdminAccess(app.ProductInsights, "DELETE /sites/{id}/analytics", s.resetSite)
	r.Product(app.ProductInsights, "PUT /sites/{id}/quota", s.setSiteQuota)
	r.ProductAdminAccess(app.ProductInsights, "PUT /sites/{id}/origin", s.setSiteOrigin)
	r.ProductAdminAccess(app.ProductInsights, "PUT /sites/{id}/posthog-errors", s.setSitePosthogErrors)
	r.ProductAdminAccess(app.ProductInsights, "PUT /sites/{id}/posthog-logs", s.setSitePosthogLogs)
	r.ProductAdminAccess(app.ProductInsights, "PUT /sites/{id}/public", s.updateSitePublic)
	r.Product(app.ProductFlags, "GET /sites/{id}/flags", s.listFlags)
	r.Product(app.ProductFlags, "POST /sites/{id}/flags", s.createFlag)
	r.Product(app.ProductFlags, "PUT /sites/{id}/flags/{flag_id}", s.updateFlag)
	r.Product(app.ProductFlags, "DELETE /sites/{id}/flags/{flag_id}", s.deleteFlag)
	r.Product(app.ProductInsights, "GET /sites/{id}/overview", s.siteOverview)
	r.Product(app.ProductInsights, "GET /sites/{id}/breakdown/{dimension}", s.siteBreakdown)
	r.Product(app.ProductInsights, "GET /sites/{id}/realtime", s.siteRealtime)
	r.Product(app.ProductInsights, "GET /sites/{id}/vitals", s.siteVitals)
	r.Product(app.ProductInsights, "GET /sites/{id}/events", s.siteEvents)
	r.Product(app.ProductInsights, "GET /sites/{id}/events/{name}/properties", s.eventProperties)
	r.Product(app.ProductInsights, "GET /sites/{id}/visitors", s.siteVisitors)
	r.Product(app.ProductInsights, "GET /sites/{id}/visitors/{visitor_id}", s.visitorDetail)
	r.Product(app.ProductInsights, "GET /link-hosts", s.listLinkHosts)
	r.Product(app.ProductInsights, "POST /link-hosts", s.createLinkHost)
	r.Product(app.ProductInsights, "PUT /link-hosts/{id}", s.updateLinkHost)
	r.Product(app.ProductInsights, "DELETE /link-hosts/{id}", s.deleteLinkHost)
	r.Product(app.ProductInsights, "GET /links", s.listLinks)
	r.Product(app.ProductInsights, "POST /links", s.createLink)
	r.Product(app.ProductInsights, "GET /links/{id}", s.getLink)
	r.Product(app.ProductInsights, "PUT /links/{id}", s.updateLink)
	r.Product(app.ProductInsights, "DELETE /links/{id}", s.deleteLink)
	r.ProductAdminAccess(app.ProductInsights, "PUT /links/{id}/public", s.updateLinkPublic)
	r.Product(app.ProductInsights, "GET /links/{id}/overview", s.linkOverview)
	r.Product(app.ProductInsights, "GET /links/{id}/breakdown/{dimension}", s.linkBreakdown)
	r.Product(app.ProductDomains, "GET /domains", s.listDomains)
	r.Product(app.ProductDomains, "POST /domains", s.createDomain)
	r.Product(app.ProductDomains, "DELETE /domains/{id}", s.deleteDomain)
	r.Product(app.ProductDomains, "POST /domains/{id}/verify", s.verifyDomain)
	r.Open("GET /public/sites/{slug}/overview", s.publicSiteOverview)
	r.Open("GET /public/sites/{slug}/{dimension}", s.publicSiteDimension)
	r.Open("GET /public/links/{slug}/overview", s.publicLinkOverview)
	r.Open("GET /public/links/{slug}/{dimension}", s.publicLinkDimension)

	r.Ingest("POST /receive", s.receive)
	r.Ingest("OPTIONS /receive", preflight)
	registerPosthog(r, s)

	r.Root("GET /data.js", script)
	r.Root("OPTIONS /data.js", preflight)
	r.Root("GET /go/{slug...}", s.shortLink)
	r.Root("HEAD /go/{slug...}", s.shortLink)

	a.Hooks.HostRedirect = s.hostRedirect
}
