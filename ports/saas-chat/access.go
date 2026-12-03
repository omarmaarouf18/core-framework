package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/omarmaarouf18/weft/kit/svcclient"
)

// Access decides who may read and write a channel:
//
//	ticket:<id>  the customer, the assigned agent or the assigned reviewer
//	fleet:<id>   the owner whose id it is, if auth-service says role=owner
//	job:<id>     the job's customer, owner, assigned courier, or the courier
//	             it is currently offered to (user-service)
//
// Any other channel is refused. Lookup failures return errUnavailable
// (fail closed: the caller answers 503, never "allowed").
type Access struct {
	store    Store
	identity *Identity
	users    *svcclient.Client
}

func (a *Access) Can(ctx context.Context, userID, channel string) (bool, error) {
	kind, id, ok := strings.Cut(channel, ":")
	if !ok || id == "" || userID == "" {
		return false, nil
	}
	switch kind {
	case "ticket":
		t, err := a.store.Ticket(ctx, id)
		if errors.Is(err, errNotFound) {
			return false, nil
		}
		if err != nil {
			return false, errUnavailable
		}
		return t.HasMember(userID), nil
	case "fleet":
		if userID != id {
			return false, nil
		}
		u, err := a.identity.lookupUser(ctx, userID)
		if errors.Is(err, errUnauthenticated) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return u.Role == "owner", nil
	case "job":
		var job struct {
			OwnerID         string `json:"owner_id"`
			EmployeeID      string `json:"employee_id"`
			UserID          string `json:"user_id"`
			Status          string `json:"status"`
			OfferedEmployee string `json:"current_offered_employee_id"`
		}
		err := a.users.Get(ctx, "/users/jobs/get?id="+url.QueryEscape(id), &job)
		if st := svcclient.StatusOf(err); st == http.StatusNotFound {
			return false, nil
		}
		if err != nil {
			return false, errUnavailable
		}
		offered := job.Status == "pending_dispatch" && job.OfferedEmployee != "" && userID == job.OfferedEmployee
		return userID == job.OwnerID || userID == job.UserID || (job.EmployeeID != "" && userID == job.EmployeeID) || offered, nil
	default:
		return false, nil
	}
}
