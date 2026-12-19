/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	orgModel "github.com/wso2/identity-customer-data-service/internal/organization/model"
	orgService "github.com/wso2/identity-customer-data-service/internal/organization/service"
	"github.com/wso2/identity-customer-data-service/internal/system/constants"
	errors2 "github.com/wso2/identity-customer-data-service/internal/system/errors"
	"github.com/wso2/identity-customer-data-service/internal/system/log"
	"github.com/wso2/identity-customer-data-service/internal/system/security"
)

// RecoverUnknownSubOrg accepts a profile sync for a sub organization that CDS does not store yet. The identity
// server shares the root organization's admin into a new sub organization and sends that user's profile sync
// before the ORG_CREATED event that stores the organization, so the sync arrives for an organization CDS cannot
// resolve yet and is refused with CDS-17006, and the user never gets a profile there (issue #413). The
// organization is stored from the identity server the way its event stores it, and the event that follows finds
// it stored, so the two calls of the same moment no longer have to arrive in that order.
//
// A request to any other endpoint is refused with the same error as before, and so is a sync for an
// organization that the identity server does not report under the primary organization of the path.
func RecoverUnknownSubOrg(ctx context.Context, r *http.Request, primaryHandle, orgID string) (string, error) {
	if r.Method != http.MethodPost || !isProfileSyncPath(r.URL.Path, primaryHandle, orgID) {
		return "", subOrgNotInTree(primaryHandle, orgID)
	}
	// Only the identity server stores an organization this way, so the request must carry its credentials.
	if err := security.AuthnWithAdminCredentials(r); err != nil {
		return "", err
	}
	log.GetLogger().Info(fmt.Sprintf("Storing organization '%s' of primary organization '%s' before its event, "+
		"for the profile sync that arrived first.", orgID, primaryHandle))
	if err := orgService.HandleSyncEvent(ctx, primaryHandle, orgModel.SyncEvent{
		Event: orgModel.EventOrgCreated, OrgID: orgID,
	}); err != nil {
		return "", err
	}
	// The organization is accepted only on the path of its own tree. The event above stores nothing when the
	// identity server does not report the organization under the primary organization of the path, so a lookup
	// by ID alone would accept an organization of another primary organization, a primary organization or a
	// deleted one, and route the request to its tenant. The routing check refuses them as the resolver does.
	return orgService.SubOrgHandleOf(ctx, primaryHandle, orgID)
}

// isProfileSyncPath reports whether path is the profile sync endpoint of the organization on the path. The path
// is the one of the request, so it still holds the /t/{primary}/o/{org_id} prefix.
func isProfileSyncPath(path, primaryHandle, orgID string) bool {
	return strings.TrimSuffix(path, "/") ==
		fmt.Sprintf("/t/%s/o/%s%s/v1/profiles/sync", primaryHandle, orgID, constants.APIBasePath)
}

// subOrgNotInTree is the refusal of a sub organization path whose organization CDS does not store.
func subOrgNotInTree(primaryHandle, orgID string) error {
	return errors2.NewClientError(errors2.ErrorMessage{
		Code:    errors2.OrganizationNotFound.Code,
		Message: errors2.OrganizationNotFound.Message,
		Description: fmt.Sprintf("The organization '%s' is not in the organization tree of '%s'.", orgID,
			primaryHandle),
	}, http.StatusNotFound)
}
