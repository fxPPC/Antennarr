package main

import (
	"antennarr/internal/admin"
	"antennarr/internal/catalog"
)

type autofeedHost struct {
	api *admin.API
}

func (h autofeedHost) QueuedAccountCount() (int, error) {
	return h.api.Store.QueuedAccountCount()
}

func (h autofeedHost) SubmitAutofeed(url, key string) (catalog.ImportJob, error) {
	return h.api.SubmitImport(admin.ImportSubmission{
		Text: url, Origin: admin.ImportAutofeed, Authorised: true, IdempotencyKey: key,
	})
}

func (h autofeedHost) AutofeedReplay(url, key string) (bool, error) {
	_, found, err := h.api.Store.FindImportReplay(key, string(admin.ImportAutofeed)+"\x00"+url)
	return found, err
}

func (h autofeedHost) LatestAutofeedJob() (catalog.ImportJob, error) {
	return h.api.Store.LatestImportJobForOrigin(string(admin.ImportAutofeed))
}
