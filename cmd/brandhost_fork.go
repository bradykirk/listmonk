package main

// FORK(hcm): brand-scoped public pages and the list-scoped unsubscribe route.
// Plan: email-infra docs/plans/2026-11-15-creator-welcome-and-brand-pages.md
// (Part B). Logic and DB tests: internal/brands/publichost.go.

import (
	"net/http"

	"github.com/knadh/listmonk/internal/brands"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v4"
)

const ctxPublicBrand = "fork_public_brand"

type publicBrandResult struct {
	b   brands.Brand
	ok  bool
	err error
}

// publicBrand returns the brand whose link host is the request host. The
// result is cached on the request context.
func (a *App) publicBrand(c echo.Context) (brands.Brand, bool, error) {
	if v, ok := c.Get(ctxPublicBrand).(publicBrandResult); ok {
		return v.b, v.ok, v.err
	}
	var r publicBrandResult
	if a.brands != nil {
		r.b, r.ok, r.err = a.brands.BrandForHost(c.Request().Host)
	}
	if r.err != nil {
		a.log.Printf("brand host lookup (%s): %v", c.Request().Host, r.err)
	}
	c.Set(ctxPublicBrand, r)
	return r.b, r.ok, r.err
}

func (a *App) renderPublicError(c echo.Context) error {
	return c.Render(http.StatusInternalServerError, tplMessage,
		makeMsgTpl(a.i18n.T("public.errorTitle"), "", a.i18n.T("public.errorProcessingRequest")))
}

func (a *App) renderPublicNotFound(c echo.Context) error {
	return c.Render(http.StatusNotFound, tplMessage,
		makeMsgTpl("404 - "+a.i18n.T("public.notFoundTitle"), "", ""))
}

// notOnBrandHost wraps a public route that a brand host must not serve
// (public form, public lists API, archive, opt-in, export, wipe): 404 there.
func (a *App) notOnBrandHost(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, ok, err := a.publicBrand(c)
		if err != nil {
			return a.renderPublicError(c)
		}
		if ok {
			return a.renderPublicNotFound(c)
		}
		return next(c)
	}
}

// brandUnsubTpl is the unsubscribe page on a brand host: one button, no
// preferences, blocklist, export or wipe.
func (a *App) brandUnsubTpl(s models.Subscriber, subUUID string) unsubTpl {
	return unsubTpl{
		Subscriber: s,
		SubUUID:    subUUID,
		publicTpl:  publicTpl{Title: a.i18n.T("public.unsubscribeTitle")},
	}
}

func (a *App) renderUnsubscribed(c echo.Context) error {
	return c.Render(http.StatusOK, tplMessage,
		makeMsgTpl(a.i18n.T("public.unsubbedTitle"), "", a.i18n.T("public.unsubbedInfo")))
}

// brandUnsubscribeCampaign handles POST /subscription/:campUUID/:subUUID on a
// brand host: it unsubscribes only from the campaign's lists that belong to
// the brand, whatever the form says (manage, blocklist and list choices are
// ignored).
func (a *App) brandUnsubscribeCampaign(c echo.Context, b brands.Brand) error {
	campID, ids, ok, err := a.brands.Store.CampaignListIDs(c.Param("campUUID"))
	if err != nil {
		a.log.Printf("brand unsubscribe: campaign lists: %v", err)
		return a.renderPublicError(c)
	}
	if !ok {
		return a.renderPublicNotFound(c)
	}
	own, err := a.brands.ListsOfBrand(b.Slug, ids)
	if err != nil {
		a.log.Printf("brand unsubscribe: list brands: %v", err)
		return a.renderPublicError(c)
	}
	if len(own) == 0 {
		return a.renderPublicNotFound(c)
	}
	sub, err := a.core.GetSubscriber(0, c.Param("subUUID"), "")
	if err != nil {
		return a.renderPublicError(c)
	}
	if _, err := a.brands.Store.UnsubscribeFromLists(sub.ID, own, campID); err != nil {
		a.log.Printf("brand unsubscribe: %v", err)
		return a.renderPublicError(c)
	}
	return a.renderUnsubscribed(c)
}

// brandListFromRequest checks a /unsubscribe/:listUUID/:subUUID request.
// done=true: the response is written (500, or 404 for a host that is not a
// brand host or a list of another brand); return resp. Otherwise found=false
// means the list UUID does not exist (for example a deleted list).
func (a *App) brandListFromRequest(c echo.Context) (listID int, found, done bool, resp error) {
	b, ok, err := a.publicBrand(c)
	if err != nil {
		return 0, false, true, a.renderPublicError(c)
	}
	if !ok {
		return 0, false, true, a.renderPublicNotFound(c)
	}
	id, exists, err := a.brands.Store.ListIDByUUID(c.Param("listUUID"))
	if err != nil {
		a.log.Printf("brand unsubscribe: list lookup: %v", err)
		return 0, false, true, a.renderPublicError(c)
	}
	if !exists {
		return 0, false, false, nil
	}
	own, err := a.brands.ListsOfBrand(b.Slug, []int{id})
	if err != nil {
		a.log.Printf("brand unsubscribe: list brands: %v", err)
		return 0, false, true, a.renderPublicError(c)
	}
	if len(own) == 0 {
		return 0, false, true, a.renderPublicNotFound(c)
	}
	return id, true, false, nil
}

func (a *App) renderNotSubscribed(c echo.Context) error {
	return c.Render(http.StatusOK, tplMessage,
		makeMsgTpl(a.i18n.T("public.noSubTitle"), "", a.i18n.Ts("public.noSubInfo")))
}

// BrandUnsubscribePage handles GET /unsubscribe/:listUUID/:subUUID: the
// confirm page (one button that POSTs to the same URL). It changes nothing.
func (a *App) BrandUnsubscribePage(c echo.Context) error {
	_, found, done, resp := a.brandListFromRequest(c)
	if done {
		return resp
	}
	if !found {
		return a.renderNotSubscribed(c)
	}
	subUUID := c.Param("subUUID")
	s, err := a.core.GetSubscriber(0, subUUID, "")
	if err != nil {
		return a.renderPublicError(c)
	}
	return c.Render(http.StatusOK, "subscription", a.brandUnsubTpl(s, subUUID))
}

// BrandUnsubscribe handles POST /unsubscribe/:listUUID/:subUUID, including
// RFC 8058 one-click (any body). It unsubscribes the subscriber from that one
// list only and never blocklists. A repeat answers the same page.
func (a *App) BrandUnsubscribe(c echo.Context) error {
	listID, found, done, resp := a.brandListFromRequest(c)
	if done {
		return resp
	}
	if !found {
		return a.renderNotSubscribed(c)
	}
	s, err := a.core.GetSubscriber(0, c.Param("subUUID"), "")
	if err != nil {
		return a.renderPublicError(c)
	}
	if _, err := a.brands.Store.UnsubscribeFromLists(s.ID, []int{listID}, 0); err != nil {
		a.log.Printf("brand unsubscribe: %v", err)
		return a.renderPublicError(c)
	}
	return a.renderUnsubscribed(c)
}
