// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { listExperimentRunAsAccounts, listRunAsAccounts } from "./service";
import {
    createClaimMappingV2,
    createRoleV2,
    createSystemUserV2,
    deleteClaimMappingV2,
    deleteRoleV2,
    deleteSystemUserV2,
    getDefaultRolesV2,
    getRoleV2,
    getServiceAccountDependentsV2,
    getSystemUserV2,
    getUserRoleGrantsV2,
    getUserV2,
    listClaimMappingsV2,
    listComponentAccessUsersV2,
    listRolesV2,
    listScopeCatalogV2,
    listSystemUsersV2,
    listUsersV2,
    setDefaultRolesV2,
    setUserRoleGrantsV2,
    updateClaimMappingV2,
    updateRoleV2,
    updateSystemUserV2,
} from "./v2";

export const componentAccessApi = { listUsers: listComponentAccessUsersV2 };

export const rbacApi = {
    listRoles: listRolesV2,
    listScopeCatalog: listScopeCatalogV2,
    getRole: getRoleV2,
    createRole: createRoleV2,
    updateRole: updateRoleV2,
    deleteRole: deleteRoleV2,
    getDefaultRoles: getDefaultRolesV2,
    setDefaultRoles: setDefaultRolesV2,
    listUsers: listUsersV2,
    getUser: getUserV2,
    getUserRoleGrants: getUserRoleGrantsV2,
    setUserRoleGrants: setUserRoleGrantsV2,
    listSystemUsers: listSystemUsersV2,
    getSystemUser: getSystemUserV2,
    getServiceAccountDependents: getServiceAccountDependentsV2,
    createSystemUser: createSystemUserV2,
    updateSystemUser: updateSystemUserV2,
    deleteSystemUser: deleteSystemUserV2,
    listRunAsAccounts,
    listExperimentRunAsAccounts,
    listClaimMappings: listClaimMappingsV2,
    createClaimMapping: createClaimMappingV2,
    updateClaimMapping: updateClaimMappingV2,
    deleteClaimMapping: deleteClaimMappingV2,
};
