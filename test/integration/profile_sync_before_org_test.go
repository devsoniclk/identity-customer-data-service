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

package integration

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	orgModel "github.com/wso2/identity-customer-data-service/internal/organization/model"
	orgStore "github.com/wso2/identity-customer-data-service/internal/organization/store"
	profileService "github.com/wso2/identity-customer-data-service/internal/profile/service"
	"github.com/wso2/identity-customer-data-service/internal/system/constants"
)

// Test_ProfileSync_BeforeOrgCreated covers issue #413. The identity server shares the root organization's admin
// into a new sub organization and sends that user's profile sync before the ORG_CREATED event of the sub
// organization. The sync must be accepted, so that the user has a profile in the new organization, and it must
// not open the sync endpoint to an organization that the identity server does not report.
func Test_ProfileSync_BeforeOrgCreated(t *testing.T) {
	t.Run("Sync_before_the_event_stores_the_profile", func(t *testing.T) {
		f := setUpB2BFixture(t)
		// CDS is enabled for a sub organization by the access policy of its tree, which exists before the
		// organization is created.
		f.grantAccess(t, `{"mode":"all"}`)
		sub := newB2BOrg("late")
		f.idp.Put(idpOrg(sub, "Late", f.a.ID, orgModel.StatusActive))

		userID := "shared-admin-" + uuid.New().String()
		body := fmt.Sprintf(`{"event":%q,"userId":%q,"orgHandle":%q}`,
			constants.AddUserEvent, userID, sub.Handle)
		syncPath := fmt.Sprintf("/t/%s/o/%s/cds/api/v1/profiles/sync", f.primary.Handle, sub.ID)

		code, response := f.send(t, syncPath, basicAuth(orgScopeAdminUser, orgScopeAdminPassword),
			http.MethodPost, body)
		require.Equal(t, http.StatusOK, code, string(response))
		assertProfileOf(t, userID, sub.ID, "the profile sync of the shared user was accepted")

		// The event that follows finds the organization stored and changes nothing.
		code, response = f.sendEvent(t, orgModel.EventOrgCreated, sub.ID)
		require.Equal(t, http.StatusNoContent, code, string(response))
		assert.Equal(t, sub.Handle, storedOrg(t, sub.ID).OrgHandle)
		assertProfileOf(t, userID, sub.ID, "the organization event kept the profile")
	})

	t.Run("Sync_for_an_organization_the_identity_server_does_not_report", func(t *testing.T) {
		f := setUpB2BFixture(t)
		unknown := uuid.New().String()
		body := fmt.Sprintf(`{"event":%q,"userId":%q,"orgHandle":%q}`,
			constants.AddUserEvent, "user-"+uuid.New().String(), "unknown-"+uuid.New().String())
		code, response := f.send(t, fmt.Sprintf("/t/%s/o/%s/cds/api/v1/profiles/sync", f.primary.Handle, unknown),
			basicAuth(orgScopeAdminUser, orgScopeAdminPassword), http.MethodPost, body)
		assert.Equal(t, http.StatusNotFound, code, string(response))
		assert.Equal(t, codeOrganizationNotFound, errorCode(t, response))
		assert.Nil(t, storedOrg(t, unknown))
	})

	t.Run("Sync_without_the_admin_credentials_stores_no_organization", func(t *testing.T) {
		f := setUpB2BFixture(t)
		sub := newB2BOrg("late")
		f.idp.Put(idpOrg(sub, "Late", f.a.ID, orgModel.StatusActive))

		code, response := f.send(t, fmt.Sprintf("/t/%s/o/%s/cds/api/v1/profiles/sync", f.primary.Handle, sub.ID),
			"Bearer not-the-admin", http.MethodPost, "{}")
		assert.Equal(t, http.StatusUnauthorized, code, string(response))
		assert.Nil(t, storedOrg(t, sub.ID), "a sync without the admin credentials does not store the organization")
	})

	t.Run("Another_endpoint_on_an_unknown_organization_is_refused", func(t *testing.T) {
		f := setUpB2BFixture(t)
		sub := newB2BOrg("late")
		f.idp.Put(idpOrg(sub, "Late", f.a.ID, orgModel.StatusActive))

		code, response := f.callChildID(t, sub.ID, f.primaryToken, http.MethodGet, "/profiles", "")
		assert.Equal(t, http.StatusNotFound, code, string(response))
		assert.Equal(t, codeOrganizationNotFound, errorCode(t, response))
		assert.Nil(t, storedOrg(t, sub.ID), "a read of an unknown organization does not store it")
	})

	t.Run("A_path_that_is_not_the_sync_endpoint_stores_no_organization", func(t *testing.T) {
		f := setUpB2BFixture(t)
		sub := newB2BOrg("late")
		f.idp.Put(idpOrg(sub, "Late", f.a.ID, orgModel.StatusActive))

		// A remaining path below the organization prefix is not the sync endpoint, so it must not store
		// the organization even though it ends with the path of the endpoint.
		code, response := f.send(t,
			fmt.Sprintf("/t/%s/o/%s/extra/cds/api/v1/profiles/sync", f.primary.Handle, sub.ID),
			basicAuth(orgScopeAdminUser, orgScopeAdminPassword), http.MethodPost, "{}")
		assert.Nil(t, storedOrg(t, sub.ID), "a path that is not the sync endpoint does not store the organization")
		assert.Equal(t, http.StatusNotFound, code, string(response))
		assert.Equal(t, codeOrganizationNotFound, errorCode(t, response))
	})

	t.Run("Sync_for_the_organization_of_another_primary_is_refused", func(t *testing.T) {
		f := setUpB2BFixture(t)
		// A sub organization that CDS stores under another primary organization. Its path below this
		// primary organization is not its own, so the sync must be refused and must write nothing.
		otherPrimaryID := uuid.New().String()
		other := newB2BOrg("other")
		require.NoError(t, orgStore.UpsertOrganization(context.Background(), orgModel.Organization{
			OrgID: otherPrimaryID, OrgHandle: "other-root-" + uuid.New().String(), OrgName: "Other",
			ParentOrgID: "", PrimaryOrgID: otherPrimaryID, Status: orgModel.StatusActive,
		}))
		require.NoError(t, orgStore.UpsertOrganization(context.Background(), orgModel.Organization{
			OrgID: other.ID, OrgHandle: other.Handle, OrgName: "Other sub",
			ParentOrgID: otherPrimaryID, PrimaryOrgID: otherPrimaryID, Status: orgModel.StatusActive,
		}))

		userID := "other-tree-admin-" + uuid.New().String()
		body := fmt.Sprintf(`{"event":%q,"userId":%q,"orgHandle":%q}`,
			constants.AddUserEvent, userID, other.Handle)
		code, response := f.send(t, fmt.Sprintf("/t/%s/o/%s/cds/api/v1/profiles/sync", f.primary.Handle, other.ID),
			basicAuth(orgScopeAdminUser, orgScopeAdminPassword), http.MethodPost, body)
		assert.Equal(t, http.StatusNotFound, code, string(response))
		assert.Equal(t, codeOrganizationNotFound, errorCode(t, response))
		profile, err := profileService.GetProfilesService().FindProfileByUserID(context.Background(), userID, other.ID)
		assert.Nil(t, profile, "the refused sync wrote no profile into the organization of the other tree")
		require.Error(t, err, "the refused sync wrote no profile into the organization of the other tree")
		assert.Equal(t, other.Handle, storedOrg(t, other.ID).OrgHandle,
			"the organization of the other tree is unchanged")
	})
}

// assertProfileOf fails the test unless the user has a profile in the organization.
func assertProfileOf(t *testing.T, userID, orgID, because string) {
	t.Helper()
	profile, err := profileService.GetProfilesService().FindProfileByUserID(context.Background(), userID, orgID)
	require.NoError(t, err, because)
	require.NotNil(t, profile, because)
}
