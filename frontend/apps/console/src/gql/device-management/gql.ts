/* eslint-disable */
import * as types from './graphql';



/**
 * Map of all GraphQL operations in the project.
 *
 * This map has several performance disadvantages:
 * 1. It is not tree-shakeable, so it will include all operations in the project.
 * 2. It is not minifiable, so the string of a GraphQL query will be multiple times inside the bundle.
 * 3. It does not support dead code elimination, so it will add unused operations.
 *
 * Therefore it is highly recommended to use the babel or swc plugin for production.
 * Learn more about it here: https://the-guild.dev/graphql/codegen/plugins/presets/preset-client#reducing-bundle-size
 */
type Documents = {
    "\n  query AgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": typeof types.AgentProposalsDocument,
    "\n  query AgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }\n  }\n": typeof types.AgentProposalDetailDocument,
    "\n  mutation ApproveAgentProposal($token: String!, $digest: String!) {\n    approveAgentProposal(token: $token, digest: $digest) { token state reasons }\n  }\n": typeof types.ApproveAgentProposalDocument,
    "\n  mutation ApproveShownAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int, $valuesSeen: String) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen, valuesSeen: $valuesSeen) { token state reasons }\n  }\n": typeof types.ApproveShownAgentProposalDocument,
    "\n  mutation RejectAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": typeof types.RejectAgentProposalDocument,
    "\n  query Alarms($criteria: AlarmSearchCriteria!) {\n    alarms(criteria: $criteria) {\n      results {\n        id\n        token\n        originatorType\n        originatorId\n        originatorToken\n        alarmKey\n        metricKey\n        state\n        acknowledged\n        severity\n        raisedTime\n        clearedTime\n        acknowledgedTime\n        acknowledgedBy\n        lastValue\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AlarmsDocument,
    "\n  query AlarmsNamed($criteria: AlarmSearchCriteria!) {\n    alarms(criteria: $criteria) {\n      results {\n        id\n        token\n        originatorType\n        originatorId\n        originatorToken\n        alarmKey\n        alarmName\n        originatorName\n        metricKey\n        state\n        acknowledged\n        acknowledgedTime\n        clearedTime\n        severity\n        raisedTime\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AlarmsNamedDocument,
    "\n  query AlarmNames($tokens: [String!]!) {\n    alarmsByToken(tokens: $tokens) {\n      token\n      alarmName\n      originatorName\n    }\n  }\n": typeof types.AlarmNamesDocument,
    "\n  mutation AcknowledgeAlarm($token: String!) {\n    acknowledgeAlarm(token: $token) {\n      id\n    }\n  }\n": typeof types.AcknowledgeAlarmDocument,
    "\n  mutation AcknowledgeAlarms($tokens: [String!]!) {\n    acknowledgeAlarms(tokens: $tokens) {\n      acknowledged {\n        token\n      }\n      refusals {\n        token\n        code\n        reason\n      }\n    }\n  }\n": typeof types.AcknowledgeAlarmsDocument,
    "\n  mutation ClearAlarm($token: String!) {\n    clearAlarm(token: $token) {\n      id\n    }\n  }\n": typeof types.ClearAlarmDocument,
    "\n  subscription AlarmStream(\n    $originatorType: String\n    $originatorToken: String\n    $state: String\n    $severity: String\n    $alarmKey: String\n  ) {\n    alarmStream(\n      originatorType: $originatorType\n      originatorToken: $originatorToken\n      state: $state\n      severity: $severity\n      alarmKey: $alarmKey\n    ) {\n      eventType\n      alarmToken\n      originatorType\n      originatorId\n      originatorToken\n      alarmKey\n      metricKey\n      state\n      severity\n      previousSeverity\n      acknowledged\n      acknowledgedBy\n      lastValue\n      raisedTime\n      occurredTime\n    }\n  }\n": typeof types.AlarmStreamDocument,
    "\n  query Areas($criteria: AreaSearchCriteria!) {\n    areas(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        createdAt\n        updatedAt\n        areaType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AreasDocument,
    "\n  query AreaByToken($tokens: [String!]!) {\n    areasByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.AreaByTokenDocument,
    "\n  mutation CreateArea($request: AreaCreateRequest) {\n    createArea(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.CreateAreaDocument,
    "\n  mutation UpdateArea($token: String!, $request: AreaUpdateRequest!, $expectedUpdatedAt: String) {\n    updateArea(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.UpdateAreaDocument,
    "\n  mutation DeleteArea($token: String!) {\n    deleteArea(token: $token)\n  }\n": typeof types.DeleteAreaDocument,
    "\n  query AreaTypes($criteria: AreaTypeSearchCriteria!) {\n    areaTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AreaTypesDocument,
    "\n  query AreaTypeByToken($tokens: [String!]!) {\n    areaTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": typeof types.AreaTypeByTokenDocument,
    "\n  mutation CreateAreaType($request: AreaTypeCreateRequest) {\n    createAreaType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": typeof types.CreateAreaTypeDocument,
    "\n  mutation UpdateAreaType($token: String!, $request: AreaTypeUpdateRequest!) {\n    updateAreaType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": typeof types.UpdateAreaTypeDocument,
    "\n  mutation DeleteAreaType($token: String!) {\n    deleteAreaType(token: $token)\n  }\n": typeof types.DeleteAreaTypeDocument,
    "\n  query Assets($criteria: AssetSearchCriteria!) {\n    assets(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        properties\n        createdAt\n        updatedAt\n        assetType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AssetsDocument,
    "\n  query AssetByToken($tokens: [String!]!) {\n    assetsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.AssetByTokenDocument,
    "\n  mutation CreateAsset($request: AssetCreateRequest) {\n    createAsset(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.CreateAssetDocument,
    "\n  mutation UpdateAsset($token: String!, $request: AssetUpdateRequest!, $expectedUpdatedAt: String) {\n    updateAsset(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.UpdateAssetDocument,
    "\n  mutation DeleteAsset($token: String!) {\n    deleteAsset(token: $token)\n  }\n": typeof types.DeleteAssetDocument,
    "\n  query AssetTypes($criteria: AssetTypeSearchCriteria!) {\n    assetTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        propertySchema\n        activeVersion\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AssetTypesDocument,
    "\n  query AssetTypeByToken($tokens: [String!]!) {\n    assetTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n": typeof types.AssetTypeByTokenDocument,
    "\n  mutation CreateAssetType($request: AssetTypeCreateRequest) {\n    createAssetType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n": typeof types.CreateAssetTypeDocument,
    "\n  mutation UpdateAssetType($token: String!, $request: AssetTypeUpdateRequest!) {\n    updateAssetType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n": typeof types.UpdateAssetTypeDocument,
    "\n  mutation DeleteAssetType($token: String!) {\n    deleteAssetType(token: $token)\n  }\n": typeof types.DeleteAssetTypeDocument,
    "\n  query AssetParent($token: String!) {\n    assetParent(token: $token) {\n      id\n      token\n      name\n    }\n  }\n": typeof types.AssetParentDocument,
    "\n  query AssetAncestors($token: String!) {\n    assetAncestors(token: $token) {\n      id\n      token\n      name\n    }\n  }\n": typeof types.AssetAncestorsDocument,
    "\n  query AssetChildren($parentToken: String, $pagination: PaginationInput!) {\n    assetChildren(parentToken: $parentToken, pagination: $pagination) {\n      results {\n        id\n        token\n        name\n        assetType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AssetChildrenDocument,
    "\n  mutation SetAssetParent($childToken: String!, $parentToken: String!) {\n    setAssetParent(childToken: $childToken, parentToken: $parentToken) {\n      id\n      token\n    }\n  }\n": typeof types.SetAssetParentDocument,
    "\n  mutation ClearAssetParent($childToken: String!) {\n    clearAssetParent(childToken: $childToken)\n  }\n": typeof types.ClearAssetParentDocument,
    "\n  query AssetTypeVersions($token: String!) {\n    assetTypeVersions(token: $token) {\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n      propertySchema\n    }\n  }\n": typeof types.AssetTypeVersionsDocument,
    "\n  query ActiveAssetTypeVersion($token: String!) {\n    activeAssetTypeVersion(token: $token) {\n      version\n      label\n      publishedAt\n      propertySchema\n    }\n  }\n": typeof types.ActiveAssetTypeVersionDocument,
    "\n  mutation PublishAssetType($token: String!, $label: String, $description: String) {\n    publishAssetType(token: $token, label: $label, description: $description) {\n      version\n    }\n  }\n": typeof types.PublishAssetTypeDocument,
    "\n  mutation RollbackAssetType($token: String!, $version: Int!) {\n    rollbackAssetType(token: $token, version: $version) {\n      token\n      activeVersion\n    }\n  }\n": typeof types.RollbackAssetTypeDocument,
    "\n  query AuditEvents($criteria: AuditEventSearchCriteria!) {\n    auditEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        category\n        actor\n        operation\n        tableName\n        entityPk\n        entityLabel\n        rowsAffected\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AuditEventsDocument,
    "\n  query AutomationReviews($criteria: AutomationReviewSearchCriteria!) {\n    automationReviews(criteria: $criteria) {\n      results { token profileToken ruleToken kind state outcome createdBy createdAt approvedAt }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": typeof types.AutomationReviewsDocument,
    "\n  query AutomationReviewDetail($token: String!) {\n    automationReview(token: $token) {\n      consumedVersion token profileToken ruleToken kind state outcome reviewDigest draftDigest baselineDigest baselineVersion\n      createdBy createdAt requiredApprovals approvedAt expiresAt decidedBy decidedAt note draftAuthors reasons deviceTokens\n      profileChanges { area key change automation }\n      approvals { principal approvedAt policyRevision }\n      windows { role start end }\n      shiftWindowSeconds expectationInputs { window name expect }\n      fidelity { status reasons label }\n      expectations { index name window verdict baseline reason baselineReason evidence { device at value spanSeconds } }\n      windowResults {\n        role start end leadInStart stream firstSeq lastSeq inputDigest degraded changesTruncated\n        counts { unchanged added removed shifted contentChanged }\n        devices { device readings { key count } versions { key count } stateBase stateDraft divergence lateBase lateDraft first last }\n        changes {\n          kind device subject discriminator baseAt draftAt shiftSeconds contentChanged afterDivergence\n          baseContent { severity payload relativeExpirySeconds expiryLabel configDigest bodyDigest method }\n          draftContent { severity payload relativeExpirySeconds expiryLabel configDigest bodyDigest method }\n          reading { device at value spanSeconds }\n        }\n      }\n      inputDigest resultDigest engineBuild result matchesCurrentDraft\n    }\n  }\n": typeof types.AutomationReviewDetailDocument,
    "\n  mutation RunAutomationReview($input: RunAutomationReviewInput!) {\n    runAutomationReview(input: $input) { token }\n  }\n": typeof types.RunAutomationReviewDocument,
    "\n  mutation ApproveAutomationReview($token: String!, $digest: String!) {\n    approveAutomationReview(token: $token, digest: $digest) { token state }\n  }\n": typeof types.ApproveAutomationReviewDocument,
    "\n  mutation RejectAutomationReview($token: String!, $note: String) {\n    rejectAutomationReview(token: $token, note: $note) { token state }\n  }\n": typeof types.RejectAutomationReviewDocument,
    "\n  query AutomationReviewPolicy($profileToken: String!) {\n    automationReviewPolicy(profileToken: $profileToken) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n": typeof types.AutomationReviewPolicyDocument,
    "\n  mutation SetAutomationReviewPolicy($profileToken: String!, $settings: AutomationReviewPolicyInput!) {\n    setAutomationReviewPolicy(profileToken: $profileToken, settings: $settings) { applied policy { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } } }\n  }\n": typeof types.SetAutomationReviewPolicyDocument,
    "\n  mutation ApproveAutomationReviewPolicyChange($token: String!) {\n    approveAutomationReviewPolicyChange(token: $token) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n": typeof types.ApproveAutomationReviewPolicyChangeDocument,
    "\n  mutation CancelAutomationReviewPolicyChange($token: String!) {\n    cancelAutomationReviewPolicyChange(token: $token) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n": typeof types.CancelAutomationReviewPolicyChangeDocument,
    "\n  query AutomationReviewBreakGlass($profileToken: String!) {\n    automationReviewBreakGlass(profileToken: $profileToken) { action target reason actor at }\n  }\n": typeof types.AutomationReviewBreakGlassDocument,
    "\n  query MemberNames($tokens: [String!]!, $device: Boolean!, $asset: Boolean!, $area: Boolean!, $customer: Boolean!) {\n    devicesByToken(tokens: $tokens) @include(if: $device) {\n      token\n      name\n    }\n    assetsByToken(tokens: $tokens) @include(if: $asset) {\n      token\n      name\n    }\n    areasByToken(tokens: $tokens) @include(if: $area) {\n      token\n      name\n    }\n    customersByToken(tokens: $tokens) @include(if: $customer) {\n      token\n      name\n    }\n  }\n": typeof types.MemberNamesDocument,
    "\n  query PreviewSelector($memberType: String!, $selector: String!, $pagination: PaginationInput!) {\n    previewSelector(memberType: $memberType, selector: $selector, pagination: $pagination) {\n      valid\n      error\n      members {\n        results {\n          id\n          token\n        }\n        pagination {\n          pageStart\n          pageEnd\n          totalRecords\n        }\n      }\n    }\n  }\n": typeof types.PreviewSelectorDocument,
    "\n  query DynamicGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        memberType\n        membershipMode\n        selector\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": typeof types.DynamicGroupsDocument,
    "\n  query GroupMembers($tokens: [String!]!, $pagination: PaginationInput!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      memberType\n      members(pagination: $pagination) {\n        results {\n          id\n          token\n        }\n        pagination {\n          pageStart\n          pageEnd\n          totalRecords\n        }\n      }\n    }\n  }\n": typeof types.GroupMembersDocument,
    "\n  query BuildingsOn {\n    buildingsByToken(tokens: []) {\n      token\n    }\n  }\n": typeof types.BuildingsOnDocument,
    "\n  query BulkChangeProposal($token: String!) {\n    agentProposal(token: $token) {\n      resultRef\n      bulkChange { name kind change contractDigest maxPostsPerSecond failureThreshold ambiguityThreshold settleDeadlineSeconds currentValues { digest changed values { value valueType deviceCount } } }\n    }\n  }\n": typeof types.BulkChangeProposalDocument,
    "\n  query DeviceCredentials($criteria: DeviceCredentialSearchCriteria!) {\n    deviceCredentials(criteria: $criteria) {\n      results {\n        id\n        token\n        credentialType\n        credentialId\n        enabled\n        expiresAt\n        createdAt\n        certificate {\n          fingerprintSha256\n          subjectCn\n          serialHex\n          notAfter\n          trustAnchor {\n            token\n            name\n            enabled\n          }\n        }\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": typeof types.DeviceCredentialsDocument,
    "\n  mutation CreateDeviceCredential($request: DeviceCredentialCreateRequest) {\n    createDeviceCredential(request: $request) {\n      id\n      token\n      credentialType\n      credentialId\n      enabled\n      expiresAt\n      certificate {\n        fingerprintSha256\n        subjectCn\n        notAfter\n      }\n    }\n  }\n": typeof types.CreateDeviceCredentialDocument,
    "\n  mutation UpdateDeviceCredential($token: String!, $request: DeviceCredentialUpdateRequest!) {\n    updateDeviceCredential(token: $token, request: $request) {\n      id\n      token\n      credentialType\n      credentialId\n      enabled\n    }\n  }\n": typeof types.UpdateDeviceCredentialDocument,
    "\n  mutation DeleteDeviceCredential($token: String!) {\n    deleteDeviceCredential(token: $token)\n  }\n": typeof types.DeleteDeviceCredentialDocument,
    "\n  query Customers($criteria: CustomerSearchCriteria!) {\n    customers(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        createdAt\n        updatedAt\n        customerType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.CustomersDocument,
    "\n  query CustomerByToken($tokens: [String!]!) {\n    customersByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.CustomerByTokenDocument,
    "\n  query CustomerNames($tokens: [String!]!) {\n    customersByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n": typeof types.CustomerNamesDocument,
    "\n  mutation CreateCustomer($request: CustomerCreateRequest) {\n    createCustomer(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.CreateCustomerDocument,
    "\n  mutation UpdateCustomer($token: String!, $request: CustomerUpdateRequest!, $expectedUpdatedAt: String) {\n    updateCustomer(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.UpdateCustomerDocument,
    "\n  mutation DeleteCustomer($token: String!) {\n    deleteCustomer(token: $token)\n  }\n": typeof types.DeleteCustomerDocument,
    "\n  query CustomerTypes($criteria: CustomerTypeSearchCriteria!) {\n    customerTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.CustomerTypesDocument,
    "\n  query CustomerTypeByToken($tokens: [String!]!) {\n    customerTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": typeof types.CustomerTypeByTokenDocument,
    "\n  mutation CreateCustomerType($request: CustomerTypeCreateRequest) {\n    createCustomerType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": typeof types.CreateCustomerTypeDocument,
    "\n  mutation UpdateCustomerType($token: String!, $request: CustomerTypeUpdateRequest!) {\n    updateCustomerType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": typeof types.UpdateCustomerTypeDocument,
    "\n  mutation DeleteCustomerType($token: String!) {\n    deleteCustomerType(token: $token)\n  }\n": typeof types.DeleteCustomerTypeDocument,
    "\n  query DeviceConfiguration($deviceToken: String!) {\n    deviceConfiguration(deviceToken: $deviceToken) {\n      desired {\n        revision\n        digest\n        document\n        createdAt\n        actor\n      }\n      reported {\n        revision\n        digest\n        status\n        errors\n        reportedAt\n        lastSyncAt\n      }\n      pending\n      stale\n      undeclared\n      invalid\n    }\n  }\n": typeof types.DeviceConfigurationDocument,
    "\n  query DeviceConfigurationSummary($deviceToken: String!) {\n    deviceConfiguration(deviceToken: $deviceToken) {\n      pending\n      desired {\n        revision\n        createdAt\n      }\n      reported {\n        status\n        reportedAt\n      }\n    }\n  }\n": typeof types.DeviceConfigurationSummaryDocument,
    "\n  query DeviceConfigurationRevisions($deviceToken: String!, $pagination: PaginationInput!) {\n    deviceConfigurationRevisions(deviceToken: $deviceToken, pagination: $pagination) {\n      results {\n        revision\n        digest\n        document\n        createdAt\n        actor\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DeviceConfigurationRevisionsDocument,
    "\n  query DeviceConfigurationDeclaration($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      deviceType {\n        token\n        profile {\n          token\n          activeProfileVersion {\n            version\n            configurationDeclaration {\n              key\n              valueType\n              description\n            }\n          }\n        }\n      }\n    }\n  }\n": typeof types.DeviceConfigurationDeclarationDocument,
    "\n  mutation RestoreDeviceConfiguration($deviceToken: String!, $revision: Int!) {\n    restoreDeviceConfiguration(deviceToken: $deviceToken, revision: $revision) {\n      desired {\n        revision\n      }\n    }\n  }\n": typeof types.RestoreDeviceConfigurationDocument,
    "\n  mutation CopyDeviceConfiguration($fromDeviceToken: String!, $toDeviceToken: String!, $fromRevision: Int) {\n    copyDeviceConfiguration(\n      fromDeviceToken: $fromDeviceToken\n      toDeviceToken: $toDeviceToken\n      fromRevision: $fromRevision\n    ) {\n      desired {\n        revision\n      }\n    }\n  }\n": typeof types.CopyDeviceConfigurationDocument,
    "\n  query ProfileConfigurationDeclaration($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      configurationDeclaration {\n        key\n        valueType\n        description\n      }\n    }\n  }\n": typeof types.ProfileConfigurationDeclarationDocument,
    "\n  mutation SetDeviceProfileConfigurationDeclaration($token: String!, $keys: [ConfigurationKeyInput!]!) {\n    setDeviceProfileConfigurationDeclaration(token: $token, keys: $keys) {\n      token\n      configurationDeclaration {\n        key\n        valueType\n        description\n      }\n    }\n  }\n": typeof types.SetDeviceProfileConfigurationDeclarationDocument,
    "\n  query Devices($criteria: DeviceSearchCriteria!) {\n    devices(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        externalId\n        metadata\n        createdAt\n        enabled\n        disabledAt\n        deviceType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DevicesDocument,
    "\n  query DevicesByTokenRows($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.DevicesByTokenRowsDocument,
    "\n  query DeviceNames($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n": typeof types.DeviceNamesDocument,
    "\n  query DeviceByToken($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      externalId\n      aliases {\n        scheme\n        value\n      }\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      gateway {\n        token\n        name\n      }\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.DeviceByTokenDocument,
    "\n  query DeviceInstalledPosition($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      installedPosition {\n        latitude\n        longitude\n      }\n    }\n  }\n": typeof types.DeviceInstalledPositionDocument,
    "\n  query DeviceESIM($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      esim {\n        eid\n        iccid\n        activeProfile\n        connectivityProvider\n        source\n        observedAt\n      }\n    }\n  }\n": typeof types.DeviceEsimDocument,
    "\n  mutation SeedDeviceEsim($request: DeviceESIMSeedRequest!) {\n    seedDeviceEsim(request: $request)\n  }\n": typeof types.SeedDeviceEsimDocument,
    "\n  query DeviceTokenQuarantine($token: String!) {\n    deviceTokenQuarantine(token: $token) {\n      quarantined\n    }\n  }\n": typeof types.DeviceTokenQuarantineDocument,
    "\n  mutation CreateDevice($request: DeviceCreateRequest) {\n    createDevice(request: $request) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.CreateDeviceDocument,
    "\n  mutation CreateDevices($request: DeviceBulkCreateRequest!) {\n    createDevices(request: $request) {\n      id\n      token\n      name\n    }\n  }\n": typeof types.CreateDevicesDocument,
    "\n  mutation ImportDevices($rows: [DeviceImportRow!]!, $mode: DeviceImportMode!, $dryRun: Boolean!) {\n    importDevices(rows: $rows, mode: $mode, dryRun: $dryRun) {\n      dryRun\n      created\n      exists\n      conflict\n      invalid\n      refused\n      rows {\n        row\n        token\n        outcome\n        code\n        message\n      }\n    }\n  }\n": typeof types.ImportDevicesDocument,
    "\n  mutation UpdateDevice($token: String!, $request: DeviceUpdateRequest!, $breakGlassReason: String) {\n    updateDevice(token: $token, request: $request, breakGlassReason: $breakGlassReason) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": typeof types.UpdateDeviceDocument,
    "\n  query DeviceGateway($tokens: [String!]!, $pagination: PaginationInput!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      gateway {\n        token\n        name\n        enabled\n      }\n      children(pagination: $pagination) {\n        results {\n          token\n          name\n          enabled\n        }\n        pagination {\n          totalRecords\n        }\n      }\n    }\n  }\n": typeof types.DeviceGatewayDocument,
    "\n  mutation AssignDeviceGateway($deviceToken: String!, $gatewayToken: String!) {\n    assignDeviceGateway(deviceToken: $deviceToken, gatewayToken: $gatewayToken) {\n      token\n    }\n  }\n": typeof types.AssignDeviceGatewayDocument,
    "\n  mutation ClearDeviceGateway($deviceToken: String!) {\n    clearDeviceGateway(deviceToken: $deviceToken) {\n      token\n    }\n  }\n": typeof types.ClearDeviceGatewayDocument,
    "\n  mutation DeleteDevice($token: String!) {\n    deleteDevice(token: $token)\n  }\n": typeof types.DeleteDeviceDocument,
    "\n  query DeviceTypes($criteria: DeviceTypeSearchCriteria!) {\n    deviceTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        manufacturer\n        model\n        metadata\n        profile {\n          token\n          name\n          category\n        }\n        maintenanceWindow {\n          token\n          name\n          timezone\n        }\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DeviceTypesDocument,
    "\n  query DeviceTypeByToken($tokens: [String!]!) {\n    deviceTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n": typeof types.DeviceTypeByTokenDocument,
    "\n  mutation CreateDeviceType($request: DeviceTypeCreateRequest) {\n    createDeviceType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n": typeof types.CreateDeviceTypeDocument,
    "\n  mutation UpdateDeviceType($token: String!, $request: DeviceTypeUpdateRequest!, $breakGlassReason: String) {\n    updateDeviceType(token: $token, request: $request, breakGlassReason: $breakGlassReason) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n": typeof types.UpdateDeviceTypeDocument,
    "\n  mutation DeleteDeviceType($token: String!) {\n    deleteDeviceType(token: $token)\n  }\n": typeof types.DeleteDeviceTypeDocument,
    "\n  query EntityGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n        updatedAt\n        memberType\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.EntityGroupsDocument,
    "\n  query EntityGroupByToken($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n": typeof types.EntityGroupByTokenDocument,
    "\n  mutation CreateEntityGroup($request: EntityGroupCreateRequest) {\n    createEntityGroup(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n": typeof types.CreateEntityGroupDocument,
    "\n  mutation UpdateEntityGroup(\n    $token: String!\n    $request: EntityGroupUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateEntityGroup(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n": typeof types.UpdateEntityGroupDocument,
    "\n  mutation DeleteEntityGroup($token: String!) {\n    deleteEntityGroup(token: $token)\n  }\n": typeof types.DeleteEntityGroupDocument,
    "\n  query GroupAccess($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      memberType\n      membershipMode\n      activeVersion\n      accessScope\n    }\n  }\n": typeof types.GroupAccessDocument,
    "\n  mutation SetEntityGroupAccessScope($token: String!, $enabled: Boolean!) {\n    setEntityGroupAccessScope(token: $token, enabled: $enabled) {\n      token\n      memberType\n      membershipMode\n      activeVersion\n      accessScope\n    }\n  }\n": typeof types.SetEntityGroupAccessScopeDocument,
    "\n  mutation PublishEntityGroup($token: String!, $expectedActiveVersion: Int) {\n    publishEntityGroup(token: $token, expectedActiveVersion: $expectedActiveVersion) {\n      version\n    }\n  }\n": typeof types.PublishEntityGroupDocument,
    "\n  query AccessScopeGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n      }\n    }\n  }\n": typeof types.AccessScopeGroupsDocument,
    "\n  query GroupNames($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n": typeof types.GroupNamesDocument,
    "\n  query DeviceGroupTargets($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n        membershipMode\n        activeVersion\n      }\n      pagination { totalRecords }\n    }\n  }\n": typeof types.DeviceGroupTargetsDocument,
    "\n  query DeviceProfiles($criteria: DeviceProfileSearchCriteria!) {\n    deviceProfiles(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        category\n        activeVersion\n        deviceTypeCount\n        metadata\n        location {\n          expectedAccuracyMeters\n          expectedUpdateIntervalSeconds\n        }\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DeviceProfilesDocument,
    "\n  query DeviceProfileByToken($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n": typeof types.DeviceProfileByTokenDocument,
    "\n  query DeviceProfilePublishedVocabulary($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      activeProfileVersion {\n        version\n        metrics {\n          metricKey\n          dataType\n          unit\n          calculated\n        }\n        commands {\n          commandKey\n          name\n          description\n          parameterSchema\n          impact\n        }\n      }\n    }\n  }\n": typeof types.DeviceProfilePublishedVocabularyDocument,
    "\n  mutation CreateDeviceProfile($request: DeviceProfileCreateRequest) {\n    createDeviceProfile(request: $request) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n": typeof types.CreateDeviceProfileDocument,
    "\n  mutation UpdateDeviceProfile($token: String!, $request: DeviceProfileUpdateRequest!) {\n    updateDeviceProfile(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n": typeof types.UpdateDeviceProfileDocument,
    "\n  mutation RenameDeviceProfile($token: String!, $newToken: String!) {\n    renameDeviceProfile(token: $token, newToken: $newToken) {\n      id\n      token\n    }\n  }\n": typeof types.RenameDeviceProfileDocument,
    "\n  mutation DeleteDeviceProfile($token: String!) {\n    deleteDeviceProfile(token: $token)\n  }\n": typeof types.DeleteDeviceProfileDocument,
    "\n  query DeviceProfileVersions($token: String!) {\n    deviceProfileVersions(token: $token) {\n      automationReviewToken\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n    }\n  }\n": typeof types.DeviceProfileVersionsDocument,
    "\n  query DeviceProfileThingModel($token: String!, $offset: Int) {\n    deviceProfileVersions(token: $token, limit: 1, offset: $offset) {\n      version\n      thingModel\n    }\n  }\n": typeof types.DeviceProfileThingModelDocument,
    "\n  query FacetValues($facet: DeviceFacet!) {\n    facetValues(facet: $facet)\n  }\n": typeof types.FacetValuesDocument,
    "\n  mutation PublishDeviceProfile($token: String!, $label: String, $description: String, $automationReviewToken: String) {\n    publishDeviceProfile(token: $token, label: $label, description: $description, automationReviewToken: $automationReviewToken) {\n      version\n    }\n  }\n": typeof types.PublishDeviceProfileDocument,
    "\n  mutation RollbackDeviceProfile($token: String!, $version: Int!, $breakGlassReason: String) {\n    rollbackDeviceProfile(token: $token, version: $version, breakGlassReason: $breakGlassReason) {\n      token\n      activeVersion\n    }\n  }\n": typeof types.RollbackDeviceProfileDocument,
    "\n  query MetricDefinitions($criteria: MetricDefinitionSearchCriteria!) {\n    metricDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        enum\n        descriptor\n        metadata\n        expression\n        calculated\n        historyOnly\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.MetricDefinitionsDocument,
    "\n  query MetricDefinitionsLegacy($criteria: MetricDefinitionSearchCriteria!) {\n    metricDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        enum\n        descriptor\n        metadata\n        expression\n        calculated\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.MetricDefinitionsLegacyDocument,
    "\n  query LiveAveragesEnabled {\n    liveAveragesEnabled\n  }\n": typeof types.LiveAveragesEnabledDocument,
    "\n  mutation CreateMetricDefinition($request: MetricDefinitionCreateRequest) {\n    createMetricDefinition(request: $request) {\n      id\n      token\n    }\n  }\n": typeof types.CreateMetricDefinitionDocument,
    "\n  mutation UpdateMetricDefinition($token: String!, $request: MetricDefinitionUpdateRequest!) {\n    updateMetricDefinition(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n": typeof types.UpdateMetricDefinitionDocument,
    "\n  query TestMetricFormula(\n    $profileToken: String!\n    $expression: String!\n    $dataType: String!\n    $metricKey: String\n    $minValue: Float\n    $maxValue: Float\n    $sample: [MetricValueInput!]!\n    $constants: [MetricValueInput!]\n  ) {\n    testMetricFormula(\n      profileToken: $profileToken\n      expression: $expression\n      dataType: $dataType\n      metricKey: $metricKey\n      minValue: $minValue\n      maxValue: $maxValue\n      sample: $sample\n      constants: $constants\n    ) {\n      compileError\n      value\n      skippedReason\n      inputs\n      chain\n      measuredInputs\n      constants\n      warnings\n      estimatedCost\n    }\n  }\n": typeof types.TestMetricFormulaDocument,
    "\n  mutation DeleteMetricDefinition($token: String!) {\n    deleteMetricDefinition(token: $token)\n  }\n": typeof types.DeleteMetricDefinitionDocument,
    "\n  query CommandDefinitions($criteria: CommandDefinitionSearchCriteria!) {\n    commandDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        commandKey\n        parameterSchema\n        impact\n        metadata\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.CommandDefinitionsDocument,
    "\n  query DeviceCommandVocabulary($deviceToken: String!) {\n    deviceCommandVocabulary(deviceToken: $deviceToken) {\n      constrained\n      commands {\n        commandKey\n        name\n        description\n        parameterSchema\n      }\n    }\n  }\n": typeof types.DeviceCommandVocabularyDocument,
    "\n  query DeviceLocationDeclaration($deviceToken: String!) {\n    deviceLocationDeclaration(deviceToken: $deviceToken) {\n      declared\n      declaration {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n    }\n  }\n": typeof types.DeviceLocationDeclarationDocument,
    "\n  query DeviceMetricVocabulary($deviceToken: String!) {\n    deviceMetricVocabulary(deviceToken: $deviceToken) {\n      metrics {\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        allowedValues\n        calculated\n      }\n    }\n  }\n": typeof types.DeviceMetricVocabularyDocument,
    "\n  mutation CreateCommandDefinition($request: CommandDefinitionCreateRequest) {\n    createCommandDefinition(request: $request) {\n      id\n      token\n    }\n  }\n": typeof types.CreateCommandDefinitionDocument,
    "\n  mutation UpdateCommandDefinition($token: String!, $request: CommandDefinitionUpdateRequest!) {\n    updateCommandDefinition(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n": typeof types.UpdateCommandDefinitionDocument,
    "\n  mutation DeleteCommandDefinition($token: String!) {\n    deleteCommandDefinition(token: $token)\n  }\n": typeof types.DeleteCommandDefinitionDocument,
    "\n  query DetectionRules($criteria: DetectionRuleSearchCriteria!) {\n    detectionRules(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        definition\n        authoringGraph\n        enabled\n        metadata\n        entityGroupToken\n        entityGroupVersion\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DetectionRulesDocument,
    "\n  query ScopeGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n        memberType\n        activeVersion\n      }\n      pagination { totalRecords }\n    }\n  }\n": typeof types.ScopeGroupsDocument,
    "\n  query EntityGroupVersions($token: String!) {\n    entityGroupVersions(token: $token) {\n      version\n      selector\n      memberType\n      label\n    }\n  }\n": typeof types.EntityGroupVersionsDocument,
    "\n  mutation CreateDetectionRule($request: DetectionRuleCreateRequest!) {\n    createDetectionRule(request: $request) {\n      id\n      token\n    }\n  }\n": typeof types.CreateDetectionRuleDocument,
    "\n  mutation UpdateDetectionRule($token: String!, $request: DetectionRuleUpdateRequest!) {\n    updateDetectionRule(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n": typeof types.UpdateDetectionRuleDocument,
    "\n  mutation DeleteDetectionRule($token: String!) {\n    deleteDetectionRule(token: $token)\n  }\n": typeof types.DeleteDetectionRuleDocument,
    "\n  query CalculatedMetricPlan($profileToken: String!, $version: Int) {\n    calculatedMetricPlan(profileToken: $profileToken, version: $version) {\n      version\n      activeSince\n      calculated {\n        key\n        unit\n        expression\n        dataType\n        minValue\n        maxValue\n        newInVersion\n        changedSinceEarlier\n        nameSharedWithOtherProfiles\n        inputs\n        measuredInputs\n        constants\n      }\n      measured {\n        key\n        dataType\n      }\n    }\n  }\n": typeof types.CalculatedMetricPlanDocument,
    "\n  query EdgeAgents($criteria: EdgeAgentSearchCriteria!) {\n    edgeAgents(criteria: $criteria) {\n      results {\n        gateway {\n          id\n          token\n          name\n          enabled\n        }\n        deviceCount\n        status {\n          version\n          os\n          arch\n          reportedAt\n          overdue\n          backlogEvents\n          backlogBytes\n          droppedEvents\n          commandsEnabled\n          waitingCommands\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.EdgeAgentsDocument,
    "\n  query EntityAttributes($criteria: EntityAttributeSearchCriteria!) {\n    entityAttributes(criteria: $criteria) {\n      results {\n        id\n        entityType\n        scope\n        attrKey\n        valueType\n        value\n        lastUpdated\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": typeof types.EntityAttributesDocument,
    "\n  mutation SetEntityAttribute($request: EntityAttributeSetRequest!) {\n    setEntityAttribute(request: $request) {\n      id\n      scope\n      attrKey\n      valueType\n      value\n    }\n  }\n": typeof types.SetEntityAttributeDocument,
    "\n  mutation DeleteEntityAttribute(\n    $entityType: String!\n    $entity: String!\n    $scope: String!\n    $attrKey: String!\n  ) {\n    deleteEntityAttribute(\n      entityType: $entityType\n      entity: $entity\n      scope: $scope\n      attrKey: $attrKey\n    )\n  }\n": typeof types.DeleteEntityAttributeDocument,
    "\n  mutation ImportFacetValues($rows: [FacetValueImportRow!]!, $dryRun: Boolean!) {\n    importFacetValues(rows: $rows, dryRun: $dryRun) {\n      row\n      memberType\n      token\n      key\n      outcome\n      code\n      message\n    }\n  }\n": typeof types.ImportFacetValuesDocument,
    "\n  query FacetKeys($criteria: FacetKeySearchCriteria!) {\n    facetKeys(criteria: $criteria) {\n      results {\n        id\n        memberType\n        key\n        valueType\n        source\n        values\n        label\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.FacetKeysDocument,
    "\n  mutation SetFacetKey($request: FacetKeySetRequest!) {\n    setFacetKey(request: $request) {\n      memberType\n      key\n    }\n  }\n": typeof types.SetFacetKeyDocument,
    "\n  mutation DeleteFacetKey($memberType: String!, $key: String!) {\n    deleteFacetKey(memberType: $memberType, key: $key)\n  }\n": typeof types.DeleteFacetKeyDocument,
    "\n  query GeoFences($criteria: GeoFenceSearchCriteria!) {\n    geoFences(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        geometry\n        kind\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.GeoFencesDocument,
    "\n  query GeoFenceKinds {\n    geoFenceKinds\n  }\n": typeof types.GeoFenceKindsDocument,
    "\n  query GeoFenceByToken($tokens: [String!]!) {\n    geoFencesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n": typeof types.GeoFenceByTokenDocument,
    "\n  mutation CreateGeoFence($request: GeoFenceCreateRequest!) {\n    createGeoFence(request: $request) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n": typeof types.CreateGeoFenceDocument,
    "\n  mutation UpdateGeoFence($token: String!, $request: GeoFenceUpdateRequest!) {\n    updateGeoFence(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n": typeof types.UpdateGeoFenceDocument,
    "\n  mutation DeleteGeoFence($token: String!) {\n    deleteGeoFence(token: $token)\n  }\n": typeof types.DeleteGeoFenceDocument,
    "\n  query CurrentFenceSetVersion {\n    currentFenceSetVersion\n  }\n": typeof types.CurrentFenceSetVersionDocument,
    "\n  query GeoFenceSetSnapshot($version: Int!, $pagination: PaginationInput!) {\n    geoFenceSetSnapshot(version: $version) {\n      version\n      fences(pagination: $pagination) {\n        results {\n          token\n          geometry\n        }\n        pagination {\n          totalRecords\n        }\n      }\n    }\n  }\n": typeof types.GeoFenceSetSnapshotDocument,
    "\n  query Integrations($criteria: IntegrationSearchCriteria!) {\n    integrations(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.IntegrationsDocument,
    "\n  query IntegrationByToken($token: String!) {\n    integration(token: $token) {\n      id\n      token\n      name\n      description\n      type\n      enabled\n      identity\n      generic\n      linkMetrics\n      tokenIssuedAt\n      undecodedCount\n      lastUndecodedAt\n      lastUndecodedSample\n      lastAuthFailureAt\n      createdAt\n      updatedAt\n      deviceTypes {\n        id\n        token\n        name\n      }\n    }\n  }\n": typeof types.IntegrationByTokenDocument,
    "\n  mutation CreateIntegration($request: IntegrationCreateRequest!) {\n    createIntegration(request: $request) {\n      issuedToken\n      integration {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n    }\n  }\n": typeof types.CreateIntegrationDocument,
    "\n  mutation RotateIntegrationToken($token: String!) {\n    rotateIntegrationToken(token: $token) {\n      issuedToken\n      integration {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n    }\n  }\n": typeof types.RotateIntegrationTokenDocument,
    "\n  mutation UpdateIntegration($token: String!, $request: IntegrationUpdateRequest!) {\n    updateIntegration(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      type\n      enabled\n      identity\n      generic\n      linkMetrics\n      tokenIssuedAt\n      undecodedCount\n      lastUndecodedAt\n      lastUndecodedSample\n      lastAuthFailureAt\n      createdAt\n      updatedAt\n      deviceTypes {\n        id\n        token\n        name\n      }\n    }\n  }\n": typeof types.UpdateIntegrationDocument,
    "\n  mutation DeleteIntegration($token: String!) {\n    deleteIntegration(token: $token)\n  }\n": typeof types.DeleteIntegrationDocument,
    "\n  query UnregisteredIntegrationDevices($criteria: UnregisteredIntegrationDeviceSearchCriteria!) {\n    unregisteredIntegrationDevices(criteria: $criteria) {\n      results {\n        id\n        integration\n        scheme\n        value\n        firstSeen\n        lastSeen\n        count\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.UnregisteredIntegrationDevicesDocument,
    "\n  mutation ClearUnregisteredIntegrationDevices($integration: String!) {\n    clearUnregisteredIntegrationDevices(integration: $integration)\n  }\n": typeof types.ClearUnregisteredIntegrationDevicesDocument,
    "\n  query LocalFrames($criteria: LocalFrameSearchCriteria!) {\n    localFrames(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        revision\n        latitude\n        longitude\n        elevationMeters\n        yawDegrees\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.LocalFramesDocument,
    "\n  query LocalFrameByToken($tokens: [String!]!) {\n    localFramesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      revision\n      latitude\n      longitude\n      elevationMeters\n      yawDegrees\n      createdAt\n    }\n  }\n": typeof types.LocalFrameByTokenDocument,
    "\n  query LocalFrameRevisions($token: String!) {\n    localFrameRevisions(token: $token) {\n      revision\n      createdAt\n      latitude\n      longitude\n      elevationMeters\n      yawDegrees\n    }\n  }\n": typeof types.LocalFrameRevisionsDocument,
    "\n  mutation CreateLocalFrame($request: LocalFrameCreateRequest!) {\n    createLocalFrame(request: $request) {\n      token\n    }\n  }\n": typeof types.CreateLocalFrameDocument,
    "\n  mutation UpdateLocalFrame($token: String!, $request: LocalFrameUpdateRequest!) {\n    updateLocalFrame(token: $token, request: $request) {\n      token\n      revision\n    }\n  }\n": typeof types.UpdateLocalFrameDocument,
    "\n  mutation DeleteLocalFrame($token: String!) {\n    deleteLocalFrame(token: $token)\n  }\n": typeof types.DeleteLocalFrameDocument,
    "\n  query MaintenanceWindows($criteria: MaintenanceWindowSearchCriteria!) {\n    maintenanceWindows(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        timezone\n        slots\n        metadata\n        createdAt\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.MaintenanceWindowsDocument,
    "\n  query MaintenanceWindowByToken($tokens: [String!]!) {\n    maintenanceWindowsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.MaintenanceWindowByTokenDocument,
    "\n  mutation CreateMaintenanceWindow($request: MaintenanceWindowCreateRequest!) {\n    createMaintenanceWindow(request: $request) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.CreateMaintenanceWindowDocument,
    "\n  mutation UpdateMaintenanceWindow($token: String!, $request: MaintenanceWindowUpdateRequest!) {\n    updateMaintenanceWindow(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.UpdateMaintenanceWindowDocument,
    "\n  mutation DeleteMaintenanceWindow($token: String!) {\n    deleteMaintenanceWindow(token: $token)\n  }\n": typeof types.DeleteMaintenanceWindowDocument,
    "\n  query MaintenanceWindowOpening($token: String!, $at: String) {\n    maintenanceWindowOpening(token: $token, at: $at) {\n      found\n      openNow\n      dispatchAfter\n      closes\n    }\n  }\n": typeof types.MaintenanceWindowOpeningDocument,
    "\n  query ProfileDecoder($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      decoder {\n        kind\n        envVersion\n        input\n        document\n        maxReadings\n        estimatedCost\n      }\n      activeProfileVersion {\n        version\n        decoder {\n          kind\n          envVersion\n          input\n          document\n          maxReadings\n          estimatedCost\n        }\n      }\n    }\n  }\n": typeof types.ProfileDecoderDocument,
    "\n  mutation SetDeviceProfileDecoder($profileToken: String!, $document: String!) {\n    setDeviceProfileDecoder(profileToken: $profileToken, document: $document) {\n      token\n      decoder {\n        kind\n        envVersion\n        input\n        document\n        maxReadings\n        estimatedCost\n      }\n    }\n  }\n": typeof types.SetDeviceProfileDecoderDocument,
    "\n  mutation ClearDeviceProfileDecoder($profileToken: String!) {\n    clearDeviceProfileDecoder(profileToken: $profileToken) {\n      token\n    }\n  }\n": typeof types.ClearDeviceProfileDecoderDocument,
    "\n  query TestPayloadDecoder($input: PayloadDecoderTestInput!) {\n    testPayloadDecoder(input: $input) {\n      ok\n      ignored\n      section\n      readings {\n        key\n        value\n      }\n      skipped {\n        key\n        reason\n      }\n      error {\n        reason\n        path\n        message\n        offset\n      }\n      cost\n      vectors {\n        name\n        ok\n        error\n        cost\n      }\n      uplinks\n    }\n  }\n": typeof types.TestPayloadDecoderDocument,
    "\n  query PayloadDecoderFunctions {\n    payloadDecoderFunctions {\n      name\n      signature\n      description\n    }\n  }\n": typeof types.PayloadDecoderFunctionsDocument,
    "\n  query PayloadDecoderHealth($profileToken: String!, $minutes: Int) {\n    payloadDecoderHealth(profileToken: $profileToken, minutes: $minutes) {\n      decoded\n      ignored\n      failed\n      suppressed\n    }\n  }\n": typeof types.PayloadDecoderHealthDocument,
    "\n  query PayloadDecoderSamples($profileToken: String!) {\n    payloadDecoderSamples(profileToken: $profileToken) {\n      id\n      profileVersion\n      createdAt\n      deviceToken\n      reason\n      error\n    }\n  }\n": typeof types.PayloadDecoderSamplesDocument,
    "\n  query ProvisioningProfiles($criteria: ProvisioningProfileSearchCriteria!) {\n    provisioningProfiles(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.ProvisioningProfilesDocument,
    "\n  query ProvisioningProfileByToken($tokens: [String!]!) {\n    provisioningProfilesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      provisionKey\n      strategy\n      credentialType\n      enabled\n      expiresAt\n      maxDevices\n      provisionedDeviceCount\n      secretIssued\n      x509RenewalEnabled\n      x509RenewalGraceSeconds\n      x509RetireOnFirstUse\n      createdAt\n      updatedAt\n      deviceType {\n        id\n        token\n        name\n      }\n      trustAnchor {\n        token\n        name\n      }\n    }\n  }\n": typeof types.ProvisioningProfileByTokenDocument,
    "\n  query ProvisioningProfileRenewalKeyChange($tokens: [String!]!) {\n    provisioningProfilesByToken(tokens: $tokens) {\n      x509RenewalKeyChange\n    }\n  }\n": typeof types.ProvisioningProfileRenewalKeyChangeDocument,
    "\n  mutation SetProvisioningProfileRenewal($token: String!, $input: X509RenewalPolicyInput!) {\n    setProvisioningProfileRenewal(token: $token, input: $input) {\n      x509RenewalEnabled\n      x509RenewalGraceSeconds\n      x509RetireOnFirstUse\n    }\n  }\n": typeof types.SetProvisioningProfileRenewalDocument,
    "\n  mutation CreateProvisioningProfile($request: ProvisioningProfileCreateRequest) {\n    createProvisioningProfile(request: $request) {\n      issuedSecret\n      profile {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n    }\n  }\n": typeof types.CreateProvisioningProfileDocument,
    "\n  mutation RotateProvisioningProfileSecret($token: String!) {\n    rotateProvisioningProfileSecret(token: $token) {\n      issuedSecret\n      profile {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n    }\n  }\n": typeof types.RotateProvisioningProfileSecretDocument,
    "\n  mutation UpdateProvisioningProfile($token: String!, $request: ProvisioningProfileUpdateRequest!) {\n    updateProvisioningProfile(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      provisionKey\n      strategy\n      credentialType\n      enabled\n      expiresAt\n      maxDevices\n      provisionedDeviceCount\n      secretIssued\n      createdAt\n      updatedAt\n      deviceType {\n        id\n        token\n        name\n      }\n      trustAnchor {\n        token\n        name\n      }\n    }\n  }\n": typeof types.UpdateProvisioningProfileDocument,
    "\n  mutation DeleteProvisioningProfile($token: String!) {\n    deleteProvisioningProfile(token: $token)\n  }\n": typeof types.DeleteProvisioningProfileDocument,
    "\n  mutation RevokeProvisionedDevices($profileToken: String!) {\n    revokeProvisionedDevices(profileToken: $profileToken)\n  }\n": typeof types.RevokeProvisionedDevicesDocument,
    "\n  mutation ResetDeviceProvisioning($deviceToken: String!) {\n    resetDeviceProvisioning(deviceToken: $deviceToken)\n  }\n": typeof types.ResetDeviceProvisioningDocument,
    "\n  query EarmarkedDeviceCount($profile: String!) {\n    devices(criteria: { pageNumber: 1, pageSize: 1, expectedProvisioningProfile: $profile }) {\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": typeof types.EarmarkedDeviceCountDocument,
    "\n  query DeviceProvisioning($tokens: [String!]!, $device: String!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      expectedProvisioningProfile {\n        token\n        name\n      }\n    }\n    deviceCredentials(criteria: { pageNumber: 1, pageSize: 100, device: $device }) {\n      results {\n        token\n        enabled\n        provisioningProfile {\n          token\n          name\n        }\n      }\n    }\n  }\n": typeof types.DeviceProvisioningDocument,
    "\n  query DeviceEarmarks($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      expectedProvisioningProfile {\n        token\n        name\n      }\n    }\n  }\n": typeof types.DeviceEarmarksDocument,
    "\n  query EntityRelationships($criteria: EntityRelationshipSearchCriteria!) {\n    entityRelationships(criteria: $criteria) {\n      results {\n        id\n        token\n        sourceType\n        source {\n          id\n          token\n        }\n        targetType\n        target {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.EntityRelationshipsDocument,
    "\n  mutation CreateEntityRelationships($requests: [EntityRelationshipCreateRequest!]!) {\n    createEntityRelationships(requests: $requests) {\n      id\n      token\n    }\n  }\n": typeof types.CreateEntityRelationshipsDocument,
    "\n  mutation RemoveEntityRelationships($tokens: [String!]!) {\n    removeEntityRelationships(tokens: $tokens)\n  }\n": typeof types.RemoveEntityRelationshipsDocument,
    "\n  query DeviceReplacements($criteria: DeviceReplacementSearchCriteria!) {\n    deviceReplacements(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n        retiredCredentialTokens\n        newCredentialToken\n        newCredentialType\n        guarantee\n        confirmationReason\n        openUpdates {\n          ticket\n          podUid\n        }\n        device {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DeviceReplacementsDocument,
    "\n  query DeviceReplacementsPrevious($criteria: DeviceReplacementSearchCriteria!) {\n    deviceReplacements(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n        retiredCredentialTokens\n        newCredentialToken\n        newCredentialType\n        device {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DeviceReplacementsPreviousDocument,
    "\n  mutation ReplaceDevice($request: DeviceReplaceRequest!) {\n    replaceDevice(request: $request) {\n      device {\n        id\n        token\n      }\n      replacement {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n      }\n      newCredential {\n        id\n        token\n        credentialType\n        credentialId\n      }\n      retiredCredentialTokens\n      sessionsEnded\n    }\n  }\n": typeof types.ReplaceDeviceDocument,
    "\n  mutation ReplaceDevicePrevious($request: DeviceReplaceRequest!) {\n    replaceDevice(request: $request) {\n      device {\n        id\n        token\n      }\n      replacement {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n      }\n      newCredential {\n        id\n        token\n        credentialType\n        credentialId\n      }\n      retiredCredentialTokens\n    }\n  }\n": typeof types.ReplaceDevicePreviousDocument,
    "\n  query DeviceReplacementOperation($deviceToken: String!) {\n    deviceReplacementOperation(deviceToken: $deviceToken) {\n      operation\n      actor\n      committed\n      reason\n    }\n  }\n": typeof types.DeviceReplacementOperationDocument,
    "\n  mutation ResumeDeviceReplacement($operation: String!, $request: DeviceReplaceRequest!) {\n    resumeDeviceReplacement(operation: $operation, request: $request) {\n      replacement { id newCredentialToken retiredCredentialTokens }\n      newCredential { id token credentialType credentialId }\n    }\n  }\n": typeof types.ResumeDeviceReplacementDocument,
    "\n  query DeviceTrustAnchors($criteria: DeviceTrustAnchorSearchCriteria!) {\n    deviceTrustAnchors(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        certificatePem\n        fingerprintSha256\n        subject\n        issuer\n        notBefore\n        notAfter\n        enabled\n        credentialCount\n        profileCount\n        createdAt\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DeviceTrustAnchorsDocument,
    "\n  query DeviceTrustAnchorByToken($tokens: [String!]!) {\n    deviceTrustAnchorsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      certificatePem\n      fingerprintSha256\n      subject\n      issuer\n      notBefore\n      notAfter\n      enabled\n      credentialCount\n      profileCount\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.DeviceTrustAnchorByTokenDocument,
    "\n  mutation CreateDeviceTrustAnchor($request: DeviceTrustAnchorCreateRequest!) {\n    createDeviceTrustAnchor(request: $request) {\n      id\n      token\n      name\n      fingerprintSha256\n      subject\n      notAfter\n      enabled\n    }\n  }\n": typeof types.CreateDeviceTrustAnchorDocument,
    "\n  mutation SetDeviceTrustAnchorEnabled($token: String!, $request: DeviceTrustAnchorUpdateRequest!) {\n    updateDeviceTrustAnchor(token: $token, request: $request) {\n      id\n      token\n      enabled\n    }\n  }\n": typeof types.SetDeviceTrustAnchorEnabledDocument,
    "\n  mutation DeleteDeviceTrustAnchor($token: String!) {\n    deleteDeviceTrustAnchor(token: $token)\n  }\n": typeof types.DeleteDeviceTrustAnchorDocument,
    "\n  query ReviewZone($fenceToken: String!, $geometry: String) {\n    reviewZone(fenceToken: $fenceToken, geometry: $geometry) {\n      geometry\n      geometryDigest\n      frameToken\n      frameId\n      frameRevision\n      fenceSetVersion\n    }\n  }\n": typeof types.ReviewZoneDocument,
    "\n  mutation CreateZone($request: GeoFenceCreateRequest!, $zoneConfirmation: ZoneConfirmation!) {\n    createGeoFence(request: $request, zoneConfirmation: $zoneConfirmation) {\n      token\n    }\n  }\n": typeof types.CreateZoneDocument,
    "\n  mutation UpdateZone($token: String!, $request: GeoFenceUpdateRequest!, $zoneConfirmation: ZoneConfirmation!) {\n    updateGeoFence(token: $token, request: $request, zoneConfirmation: $zoneConfirmation) {\n      token\n    }\n  }\n": typeof types.UpdateZoneDocument,
};
const documents: Documents = {
    "\n  query AgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": types.AgentProposalsDocument,
    "\n  query AgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }\n  }\n": types.AgentProposalDetailDocument,
    "\n  mutation ApproveAgentProposal($token: String!, $digest: String!) {\n    approveAgentProposal(token: $token, digest: $digest) { token state reasons }\n  }\n": types.ApproveAgentProposalDocument,
    "\n  mutation ApproveShownAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int, $valuesSeen: String) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen, valuesSeen: $valuesSeen) { token state reasons }\n  }\n": types.ApproveShownAgentProposalDocument,
    "\n  mutation RejectAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": types.RejectAgentProposalDocument,
    "\n  query Alarms($criteria: AlarmSearchCriteria!) {\n    alarms(criteria: $criteria) {\n      results {\n        id\n        token\n        originatorType\n        originatorId\n        originatorToken\n        alarmKey\n        metricKey\n        state\n        acknowledged\n        severity\n        raisedTime\n        clearedTime\n        acknowledgedTime\n        acknowledgedBy\n        lastValue\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AlarmsDocument,
    "\n  query AlarmsNamed($criteria: AlarmSearchCriteria!) {\n    alarms(criteria: $criteria) {\n      results {\n        id\n        token\n        originatorType\n        originatorId\n        originatorToken\n        alarmKey\n        alarmName\n        originatorName\n        metricKey\n        state\n        acknowledged\n        acknowledgedTime\n        clearedTime\n        severity\n        raisedTime\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AlarmsNamedDocument,
    "\n  query AlarmNames($tokens: [String!]!) {\n    alarmsByToken(tokens: $tokens) {\n      token\n      alarmName\n      originatorName\n    }\n  }\n": types.AlarmNamesDocument,
    "\n  mutation AcknowledgeAlarm($token: String!) {\n    acknowledgeAlarm(token: $token) {\n      id\n    }\n  }\n": types.AcknowledgeAlarmDocument,
    "\n  mutation AcknowledgeAlarms($tokens: [String!]!) {\n    acknowledgeAlarms(tokens: $tokens) {\n      acknowledged {\n        token\n      }\n      refusals {\n        token\n        code\n        reason\n      }\n    }\n  }\n": types.AcknowledgeAlarmsDocument,
    "\n  mutation ClearAlarm($token: String!) {\n    clearAlarm(token: $token) {\n      id\n    }\n  }\n": types.ClearAlarmDocument,
    "\n  subscription AlarmStream(\n    $originatorType: String\n    $originatorToken: String\n    $state: String\n    $severity: String\n    $alarmKey: String\n  ) {\n    alarmStream(\n      originatorType: $originatorType\n      originatorToken: $originatorToken\n      state: $state\n      severity: $severity\n      alarmKey: $alarmKey\n    ) {\n      eventType\n      alarmToken\n      originatorType\n      originatorId\n      originatorToken\n      alarmKey\n      metricKey\n      state\n      severity\n      previousSeverity\n      acknowledged\n      acknowledgedBy\n      lastValue\n      raisedTime\n      occurredTime\n    }\n  }\n": types.AlarmStreamDocument,
    "\n  query Areas($criteria: AreaSearchCriteria!) {\n    areas(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        createdAt\n        updatedAt\n        areaType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AreasDocument,
    "\n  query AreaByToken($tokens: [String!]!) {\n    areasByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.AreaByTokenDocument,
    "\n  mutation CreateArea($request: AreaCreateRequest) {\n    createArea(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.CreateAreaDocument,
    "\n  mutation UpdateArea($token: String!, $request: AreaUpdateRequest!, $expectedUpdatedAt: String) {\n    updateArea(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.UpdateAreaDocument,
    "\n  mutation DeleteArea($token: String!) {\n    deleteArea(token: $token)\n  }\n": types.DeleteAreaDocument,
    "\n  query AreaTypes($criteria: AreaTypeSearchCriteria!) {\n    areaTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AreaTypesDocument,
    "\n  query AreaTypeByToken($tokens: [String!]!) {\n    areaTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": types.AreaTypeByTokenDocument,
    "\n  mutation CreateAreaType($request: AreaTypeCreateRequest) {\n    createAreaType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": types.CreateAreaTypeDocument,
    "\n  mutation UpdateAreaType($token: String!, $request: AreaTypeUpdateRequest!) {\n    updateAreaType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": types.UpdateAreaTypeDocument,
    "\n  mutation DeleteAreaType($token: String!) {\n    deleteAreaType(token: $token)\n  }\n": types.DeleteAreaTypeDocument,
    "\n  query Assets($criteria: AssetSearchCriteria!) {\n    assets(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        properties\n        createdAt\n        updatedAt\n        assetType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AssetsDocument,
    "\n  query AssetByToken($tokens: [String!]!) {\n    assetsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.AssetByTokenDocument,
    "\n  mutation CreateAsset($request: AssetCreateRequest) {\n    createAsset(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.CreateAssetDocument,
    "\n  mutation UpdateAsset($token: String!, $request: AssetUpdateRequest!, $expectedUpdatedAt: String) {\n    updateAsset(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.UpdateAssetDocument,
    "\n  mutation DeleteAsset($token: String!) {\n    deleteAsset(token: $token)\n  }\n": types.DeleteAssetDocument,
    "\n  query AssetTypes($criteria: AssetTypeSearchCriteria!) {\n    assetTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        propertySchema\n        activeVersion\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AssetTypesDocument,
    "\n  query AssetTypeByToken($tokens: [String!]!) {\n    assetTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n": types.AssetTypeByTokenDocument,
    "\n  mutation CreateAssetType($request: AssetTypeCreateRequest) {\n    createAssetType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n": types.CreateAssetTypeDocument,
    "\n  mutation UpdateAssetType($token: String!, $request: AssetTypeUpdateRequest!) {\n    updateAssetType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n": types.UpdateAssetTypeDocument,
    "\n  mutation DeleteAssetType($token: String!) {\n    deleteAssetType(token: $token)\n  }\n": types.DeleteAssetTypeDocument,
    "\n  query AssetParent($token: String!) {\n    assetParent(token: $token) {\n      id\n      token\n      name\n    }\n  }\n": types.AssetParentDocument,
    "\n  query AssetAncestors($token: String!) {\n    assetAncestors(token: $token) {\n      id\n      token\n      name\n    }\n  }\n": types.AssetAncestorsDocument,
    "\n  query AssetChildren($parentToken: String, $pagination: PaginationInput!) {\n    assetChildren(parentToken: $parentToken, pagination: $pagination) {\n      results {\n        id\n        token\n        name\n        assetType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AssetChildrenDocument,
    "\n  mutation SetAssetParent($childToken: String!, $parentToken: String!) {\n    setAssetParent(childToken: $childToken, parentToken: $parentToken) {\n      id\n      token\n    }\n  }\n": types.SetAssetParentDocument,
    "\n  mutation ClearAssetParent($childToken: String!) {\n    clearAssetParent(childToken: $childToken)\n  }\n": types.ClearAssetParentDocument,
    "\n  query AssetTypeVersions($token: String!) {\n    assetTypeVersions(token: $token) {\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n      propertySchema\n    }\n  }\n": types.AssetTypeVersionsDocument,
    "\n  query ActiveAssetTypeVersion($token: String!) {\n    activeAssetTypeVersion(token: $token) {\n      version\n      label\n      publishedAt\n      propertySchema\n    }\n  }\n": types.ActiveAssetTypeVersionDocument,
    "\n  mutation PublishAssetType($token: String!, $label: String, $description: String) {\n    publishAssetType(token: $token, label: $label, description: $description) {\n      version\n    }\n  }\n": types.PublishAssetTypeDocument,
    "\n  mutation RollbackAssetType($token: String!, $version: Int!) {\n    rollbackAssetType(token: $token, version: $version) {\n      token\n      activeVersion\n    }\n  }\n": types.RollbackAssetTypeDocument,
    "\n  query AuditEvents($criteria: AuditEventSearchCriteria!) {\n    auditEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        category\n        actor\n        operation\n        tableName\n        entityPk\n        entityLabel\n        rowsAffected\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AuditEventsDocument,
    "\n  query AutomationReviews($criteria: AutomationReviewSearchCriteria!) {\n    automationReviews(criteria: $criteria) {\n      results { token profileToken ruleToken kind state outcome createdBy createdAt approvedAt }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": types.AutomationReviewsDocument,
    "\n  query AutomationReviewDetail($token: String!) {\n    automationReview(token: $token) {\n      consumedVersion token profileToken ruleToken kind state outcome reviewDigest draftDigest baselineDigest baselineVersion\n      createdBy createdAt requiredApprovals approvedAt expiresAt decidedBy decidedAt note draftAuthors reasons deviceTokens\n      profileChanges { area key change automation }\n      approvals { principal approvedAt policyRevision }\n      windows { role start end }\n      shiftWindowSeconds expectationInputs { window name expect }\n      fidelity { status reasons label }\n      expectations { index name window verdict baseline reason baselineReason evidence { device at value spanSeconds } }\n      windowResults {\n        role start end leadInStart stream firstSeq lastSeq inputDigest degraded changesTruncated\n        counts { unchanged added removed shifted contentChanged }\n        devices { device readings { key count } versions { key count } stateBase stateDraft divergence lateBase lateDraft first last }\n        changes {\n          kind device subject discriminator baseAt draftAt shiftSeconds contentChanged afterDivergence\n          baseContent { severity payload relativeExpirySeconds expiryLabel configDigest bodyDigest method }\n          draftContent { severity payload relativeExpirySeconds expiryLabel configDigest bodyDigest method }\n          reading { device at value spanSeconds }\n        }\n      }\n      inputDigest resultDigest engineBuild result matchesCurrentDraft\n    }\n  }\n": types.AutomationReviewDetailDocument,
    "\n  mutation RunAutomationReview($input: RunAutomationReviewInput!) {\n    runAutomationReview(input: $input) { token }\n  }\n": types.RunAutomationReviewDocument,
    "\n  mutation ApproveAutomationReview($token: String!, $digest: String!) {\n    approveAutomationReview(token: $token, digest: $digest) { token state }\n  }\n": types.ApproveAutomationReviewDocument,
    "\n  mutation RejectAutomationReview($token: String!, $note: String) {\n    rejectAutomationReview(token: $token, note: $note) { token state }\n  }\n": types.RejectAutomationReviewDocument,
    "\n  query AutomationReviewPolicy($profileToken: String!) {\n    automationReviewPolicy(profileToken: $profileToken) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n": types.AutomationReviewPolicyDocument,
    "\n  mutation SetAutomationReviewPolicy($profileToken: String!, $settings: AutomationReviewPolicyInput!) {\n    setAutomationReviewPolicy(profileToken: $profileToken, settings: $settings) { applied policy { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } } }\n  }\n": types.SetAutomationReviewPolicyDocument,
    "\n  mutation ApproveAutomationReviewPolicyChange($token: String!) {\n    approveAutomationReviewPolicyChange(token: $token) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n": types.ApproveAutomationReviewPolicyChangeDocument,
    "\n  mutation CancelAutomationReviewPolicyChange($token: String!) {\n    cancelAutomationReviewPolicyChange(token: $token) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n": types.CancelAutomationReviewPolicyChangeDocument,
    "\n  query AutomationReviewBreakGlass($profileToken: String!) {\n    automationReviewBreakGlass(profileToken: $profileToken) { action target reason actor at }\n  }\n": types.AutomationReviewBreakGlassDocument,
    "\n  query MemberNames($tokens: [String!]!, $device: Boolean!, $asset: Boolean!, $area: Boolean!, $customer: Boolean!) {\n    devicesByToken(tokens: $tokens) @include(if: $device) {\n      token\n      name\n    }\n    assetsByToken(tokens: $tokens) @include(if: $asset) {\n      token\n      name\n    }\n    areasByToken(tokens: $tokens) @include(if: $area) {\n      token\n      name\n    }\n    customersByToken(tokens: $tokens) @include(if: $customer) {\n      token\n      name\n    }\n  }\n": types.MemberNamesDocument,
    "\n  query PreviewSelector($memberType: String!, $selector: String!, $pagination: PaginationInput!) {\n    previewSelector(memberType: $memberType, selector: $selector, pagination: $pagination) {\n      valid\n      error\n      members {\n        results {\n          id\n          token\n        }\n        pagination {\n          pageStart\n          pageEnd\n          totalRecords\n        }\n      }\n    }\n  }\n": types.PreviewSelectorDocument,
    "\n  query DynamicGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        memberType\n        membershipMode\n        selector\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": types.DynamicGroupsDocument,
    "\n  query GroupMembers($tokens: [String!]!, $pagination: PaginationInput!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      memberType\n      members(pagination: $pagination) {\n        results {\n          id\n          token\n        }\n        pagination {\n          pageStart\n          pageEnd\n          totalRecords\n        }\n      }\n    }\n  }\n": types.GroupMembersDocument,
    "\n  query BuildingsOn {\n    buildingsByToken(tokens: []) {\n      token\n    }\n  }\n": types.BuildingsOnDocument,
    "\n  query BulkChangeProposal($token: String!) {\n    agentProposal(token: $token) {\n      resultRef\n      bulkChange { name kind change contractDigest maxPostsPerSecond failureThreshold ambiguityThreshold settleDeadlineSeconds currentValues { digest changed values { value valueType deviceCount } } }\n    }\n  }\n": types.BulkChangeProposalDocument,
    "\n  query DeviceCredentials($criteria: DeviceCredentialSearchCriteria!) {\n    deviceCredentials(criteria: $criteria) {\n      results {\n        id\n        token\n        credentialType\n        credentialId\n        enabled\n        expiresAt\n        createdAt\n        certificate {\n          fingerprintSha256\n          subjectCn\n          serialHex\n          notAfter\n          trustAnchor {\n            token\n            name\n            enabled\n          }\n        }\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": types.DeviceCredentialsDocument,
    "\n  mutation CreateDeviceCredential($request: DeviceCredentialCreateRequest) {\n    createDeviceCredential(request: $request) {\n      id\n      token\n      credentialType\n      credentialId\n      enabled\n      expiresAt\n      certificate {\n        fingerprintSha256\n        subjectCn\n        notAfter\n      }\n    }\n  }\n": types.CreateDeviceCredentialDocument,
    "\n  mutation UpdateDeviceCredential($token: String!, $request: DeviceCredentialUpdateRequest!) {\n    updateDeviceCredential(token: $token, request: $request) {\n      id\n      token\n      credentialType\n      credentialId\n      enabled\n    }\n  }\n": types.UpdateDeviceCredentialDocument,
    "\n  mutation DeleteDeviceCredential($token: String!) {\n    deleteDeviceCredential(token: $token)\n  }\n": types.DeleteDeviceCredentialDocument,
    "\n  query Customers($criteria: CustomerSearchCriteria!) {\n    customers(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        createdAt\n        updatedAt\n        customerType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.CustomersDocument,
    "\n  query CustomerByToken($tokens: [String!]!) {\n    customersByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.CustomerByTokenDocument,
    "\n  query CustomerNames($tokens: [String!]!) {\n    customersByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n": types.CustomerNamesDocument,
    "\n  mutation CreateCustomer($request: CustomerCreateRequest) {\n    createCustomer(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.CreateCustomerDocument,
    "\n  mutation UpdateCustomer($token: String!, $request: CustomerUpdateRequest!, $expectedUpdatedAt: String) {\n    updateCustomer(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.UpdateCustomerDocument,
    "\n  mutation DeleteCustomer($token: String!) {\n    deleteCustomer(token: $token)\n  }\n": types.DeleteCustomerDocument,
    "\n  query CustomerTypes($criteria: CustomerTypeSearchCriteria!) {\n    customerTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.CustomerTypesDocument,
    "\n  query CustomerTypeByToken($tokens: [String!]!) {\n    customerTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": types.CustomerTypeByTokenDocument,
    "\n  mutation CreateCustomerType($request: CustomerTypeCreateRequest) {\n    createCustomerType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": types.CreateCustomerTypeDocument,
    "\n  mutation UpdateCustomerType($token: String!, $request: CustomerTypeUpdateRequest!) {\n    updateCustomerType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n": types.UpdateCustomerTypeDocument,
    "\n  mutation DeleteCustomerType($token: String!) {\n    deleteCustomerType(token: $token)\n  }\n": types.DeleteCustomerTypeDocument,
    "\n  query DeviceConfiguration($deviceToken: String!) {\n    deviceConfiguration(deviceToken: $deviceToken) {\n      desired {\n        revision\n        digest\n        document\n        createdAt\n        actor\n      }\n      reported {\n        revision\n        digest\n        status\n        errors\n        reportedAt\n        lastSyncAt\n      }\n      pending\n      stale\n      undeclared\n      invalid\n    }\n  }\n": types.DeviceConfigurationDocument,
    "\n  query DeviceConfigurationSummary($deviceToken: String!) {\n    deviceConfiguration(deviceToken: $deviceToken) {\n      pending\n      desired {\n        revision\n        createdAt\n      }\n      reported {\n        status\n        reportedAt\n      }\n    }\n  }\n": types.DeviceConfigurationSummaryDocument,
    "\n  query DeviceConfigurationRevisions($deviceToken: String!, $pagination: PaginationInput!) {\n    deviceConfigurationRevisions(deviceToken: $deviceToken, pagination: $pagination) {\n      results {\n        revision\n        digest\n        document\n        createdAt\n        actor\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DeviceConfigurationRevisionsDocument,
    "\n  query DeviceConfigurationDeclaration($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      deviceType {\n        token\n        profile {\n          token\n          activeProfileVersion {\n            version\n            configurationDeclaration {\n              key\n              valueType\n              description\n            }\n          }\n        }\n      }\n    }\n  }\n": types.DeviceConfigurationDeclarationDocument,
    "\n  mutation RestoreDeviceConfiguration($deviceToken: String!, $revision: Int!) {\n    restoreDeviceConfiguration(deviceToken: $deviceToken, revision: $revision) {\n      desired {\n        revision\n      }\n    }\n  }\n": types.RestoreDeviceConfigurationDocument,
    "\n  mutation CopyDeviceConfiguration($fromDeviceToken: String!, $toDeviceToken: String!, $fromRevision: Int) {\n    copyDeviceConfiguration(\n      fromDeviceToken: $fromDeviceToken\n      toDeviceToken: $toDeviceToken\n      fromRevision: $fromRevision\n    ) {\n      desired {\n        revision\n      }\n    }\n  }\n": types.CopyDeviceConfigurationDocument,
    "\n  query ProfileConfigurationDeclaration($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      configurationDeclaration {\n        key\n        valueType\n        description\n      }\n    }\n  }\n": types.ProfileConfigurationDeclarationDocument,
    "\n  mutation SetDeviceProfileConfigurationDeclaration($token: String!, $keys: [ConfigurationKeyInput!]!) {\n    setDeviceProfileConfigurationDeclaration(token: $token, keys: $keys) {\n      token\n      configurationDeclaration {\n        key\n        valueType\n        description\n      }\n    }\n  }\n": types.SetDeviceProfileConfigurationDeclarationDocument,
    "\n  query Devices($criteria: DeviceSearchCriteria!) {\n    devices(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        externalId\n        metadata\n        createdAt\n        enabled\n        disabledAt\n        deviceType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DevicesDocument,
    "\n  query DevicesByTokenRows($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.DevicesByTokenRowsDocument,
    "\n  query DeviceNames($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n": types.DeviceNamesDocument,
    "\n  query DeviceByToken($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      externalId\n      aliases {\n        scheme\n        value\n      }\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      gateway {\n        token\n        name\n      }\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.DeviceByTokenDocument,
    "\n  query DeviceInstalledPosition($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      installedPosition {\n        latitude\n        longitude\n      }\n    }\n  }\n": types.DeviceInstalledPositionDocument,
    "\n  query DeviceESIM($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      esim {\n        eid\n        iccid\n        activeProfile\n        connectivityProvider\n        source\n        observedAt\n      }\n    }\n  }\n": types.DeviceEsimDocument,
    "\n  mutation SeedDeviceEsim($request: DeviceESIMSeedRequest!) {\n    seedDeviceEsim(request: $request)\n  }\n": types.SeedDeviceEsimDocument,
    "\n  query DeviceTokenQuarantine($token: String!) {\n    deviceTokenQuarantine(token: $token) {\n      quarantined\n    }\n  }\n": types.DeviceTokenQuarantineDocument,
    "\n  mutation CreateDevice($request: DeviceCreateRequest) {\n    createDevice(request: $request) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.CreateDeviceDocument,
    "\n  mutation CreateDevices($request: DeviceBulkCreateRequest!) {\n    createDevices(request: $request) {\n      id\n      token\n      name\n    }\n  }\n": types.CreateDevicesDocument,
    "\n  mutation ImportDevices($rows: [DeviceImportRow!]!, $mode: DeviceImportMode!, $dryRun: Boolean!) {\n    importDevices(rows: $rows, mode: $mode, dryRun: $dryRun) {\n      dryRun\n      created\n      exists\n      conflict\n      invalid\n      refused\n      rows {\n        row\n        token\n        outcome\n        code\n        message\n      }\n    }\n  }\n": types.ImportDevicesDocument,
    "\n  mutation UpdateDevice($token: String!, $request: DeviceUpdateRequest!, $breakGlassReason: String) {\n    updateDevice(token: $token, request: $request, breakGlassReason: $breakGlassReason) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n": types.UpdateDeviceDocument,
    "\n  query DeviceGateway($tokens: [String!]!, $pagination: PaginationInput!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      gateway {\n        token\n        name\n        enabled\n      }\n      children(pagination: $pagination) {\n        results {\n          token\n          name\n          enabled\n        }\n        pagination {\n          totalRecords\n        }\n      }\n    }\n  }\n": types.DeviceGatewayDocument,
    "\n  mutation AssignDeviceGateway($deviceToken: String!, $gatewayToken: String!) {\n    assignDeviceGateway(deviceToken: $deviceToken, gatewayToken: $gatewayToken) {\n      token\n    }\n  }\n": types.AssignDeviceGatewayDocument,
    "\n  mutation ClearDeviceGateway($deviceToken: String!) {\n    clearDeviceGateway(deviceToken: $deviceToken) {\n      token\n    }\n  }\n": types.ClearDeviceGatewayDocument,
    "\n  mutation DeleteDevice($token: String!) {\n    deleteDevice(token: $token)\n  }\n": types.DeleteDeviceDocument,
    "\n  query DeviceTypes($criteria: DeviceTypeSearchCriteria!) {\n    deviceTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        manufacturer\n        model\n        metadata\n        profile {\n          token\n          name\n          category\n        }\n        maintenanceWindow {\n          token\n          name\n          timezone\n        }\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DeviceTypesDocument,
    "\n  query DeviceTypeByToken($tokens: [String!]!) {\n    deviceTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n": types.DeviceTypeByTokenDocument,
    "\n  mutation CreateDeviceType($request: DeviceTypeCreateRequest) {\n    createDeviceType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n": types.CreateDeviceTypeDocument,
    "\n  mutation UpdateDeviceType($token: String!, $request: DeviceTypeUpdateRequest!, $breakGlassReason: String) {\n    updateDeviceType(token: $token, request: $request, breakGlassReason: $breakGlassReason) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n": types.UpdateDeviceTypeDocument,
    "\n  mutation DeleteDeviceType($token: String!) {\n    deleteDeviceType(token: $token)\n  }\n": types.DeleteDeviceTypeDocument,
    "\n  query EntityGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n        updatedAt\n        memberType\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.EntityGroupsDocument,
    "\n  query EntityGroupByToken($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n": types.EntityGroupByTokenDocument,
    "\n  mutation CreateEntityGroup($request: EntityGroupCreateRequest) {\n    createEntityGroup(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n": types.CreateEntityGroupDocument,
    "\n  mutation UpdateEntityGroup(\n    $token: String!\n    $request: EntityGroupUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateEntityGroup(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n": types.UpdateEntityGroupDocument,
    "\n  mutation DeleteEntityGroup($token: String!) {\n    deleteEntityGroup(token: $token)\n  }\n": types.DeleteEntityGroupDocument,
    "\n  query GroupAccess($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      memberType\n      membershipMode\n      activeVersion\n      accessScope\n    }\n  }\n": types.GroupAccessDocument,
    "\n  mutation SetEntityGroupAccessScope($token: String!, $enabled: Boolean!) {\n    setEntityGroupAccessScope(token: $token, enabled: $enabled) {\n      token\n      memberType\n      membershipMode\n      activeVersion\n      accessScope\n    }\n  }\n": types.SetEntityGroupAccessScopeDocument,
    "\n  mutation PublishEntityGroup($token: String!, $expectedActiveVersion: Int) {\n    publishEntityGroup(token: $token, expectedActiveVersion: $expectedActiveVersion) {\n      version\n    }\n  }\n": types.PublishEntityGroupDocument,
    "\n  query AccessScopeGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n      }\n    }\n  }\n": types.AccessScopeGroupsDocument,
    "\n  query GroupNames($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n": types.GroupNamesDocument,
    "\n  query DeviceGroupTargets($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n        membershipMode\n        activeVersion\n      }\n      pagination { totalRecords }\n    }\n  }\n": types.DeviceGroupTargetsDocument,
    "\n  query DeviceProfiles($criteria: DeviceProfileSearchCriteria!) {\n    deviceProfiles(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        category\n        activeVersion\n        deviceTypeCount\n        metadata\n        location {\n          expectedAccuracyMeters\n          expectedUpdateIntervalSeconds\n        }\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DeviceProfilesDocument,
    "\n  query DeviceProfileByToken($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n": types.DeviceProfileByTokenDocument,
    "\n  query DeviceProfilePublishedVocabulary($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      activeProfileVersion {\n        version\n        metrics {\n          metricKey\n          dataType\n          unit\n          calculated\n        }\n        commands {\n          commandKey\n          name\n          description\n          parameterSchema\n          impact\n        }\n      }\n    }\n  }\n": types.DeviceProfilePublishedVocabularyDocument,
    "\n  mutation CreateDeviceProfile($request: DeviceProfileCreateRequest) {\n    createDeviceProfile(request: $request) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n": types.CreateDeviceProfileDocument,
    "\n  mutation UpdateDeviceProfile($token: String!, $request: DeviceProfileUpdateRequest!) {\n    updateDeviceProfile(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n": types.UpdateDeviceProfileDocument,
    "\n  mutation RenameDeviceProfile($token: String!, $newToken: String!) {\n    renameDeviceProfile(token: $token, newToken: $newToken) {\n      id\n      token\n    }\n  }\n": types.RenameDeviceProfileDocument,
    "\n  mutation DeleteDeviceProfile($token: String!) {\n    deleteDeviceProfile(token: $token)\n  }\n": types.DeleteDeviceProfileDocument,
    "\n  query DeviceProfileVersions($token: String!) {\n    deviceProfileVersions(token: $token) {\n      automationReviewToken\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n    }\n  }\n": types.DeviceProfileVersionsDocument,
    "\n  query DeviceProfileThingModel($token: String!, $offset: Int) {\n    deviceProfileVersions(token: $token, limit: 1, offset: $offset) {\n      version\n      thingModel\n    }\n  }\n": types.DeviceProfileThingModelDocument,
    "\n  query FacetValues($facet: DeviceFacet!) {\n    facetValues(facet: $facet)\n  }\n": types.FacetValuesDocument,
    "\n  mutation PublishDeviceProfile($token: String!, $label: String, $description: String, $automationReviewToken: String) {\n    publishDeviceProfile(token: $token, label: $label, description: $description, automationReviewToken: $automationReviewToken) {\n      version\n    }\n  }\n": types.PublishDeviceProfileDocument,
    "\n  mutation RollbackDeviceProfile($token: String!, $version: Int!, $breakGlassReason: String) {\n    rollbackDeviceProfile(token: $token, version: $version, breakGlassReason: $breakGlassReason) {\n      token\n      activeVersion\n    }\n  }\n": types.RollbackDeviceProfileDocument,
    "\n  query MetricDefinitions($criteria: MetricDefinitionSearchCriteria!) {\n    metricDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        enum\n        descriptor\n        metadata\n        expression\n        calculated\n        historyOnly\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.MetricDefinitionsDocument,
    "\n  query MetricDefinitionsLegacy($criteria: MetricDefinitionSearchCriteria!) {\n    metricDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        enum\n        descriptor\n        metadata\n        expression\n        calculated\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.MetricDefinitionsLegacyDocument,
    "\n  query LiveAveragesEnabled {\n    liveAveragesEnabled\n  }\n": types.LiveAveragesEnabledDocument,
    "\n  mutation CreateMetricDefinition($request: MetricDefinitionCreateRequest) {\n    createMetricDefinition(request: $request) {\n      id\n      token\n    }\n  }\n": types.CreateMetricDefinitionDocument,
    "\n  mutation UpdateMetricDefinition($token: String!, $request: MetricDefinitionUpdateRequest!) {\n    updateMetricDefinition(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n": types.UpdateMetricDefinitionDocument,
    "\n  query TestMetricFormula(\n    $profileToken: String!\n    $expression: String!\n    $dataType: String!\n    $metricKey: String\n    $minValue: Float\n    $maxValue: Float\n    $sample: [MetricValueInput!]!\n    $constants: [MetricValueInput!]\n  ) {\n    testMetricFormula(\n      profileToken: $profileToken\n      expression: $expression\n      dataType: $dataType\n      metricKey: $metricKey\n      minValue: $minValue\n      maxValue: $maxValue\n      sample: $sample\n      constants: $constants\n    ) {\n      compileError\n      value\n      skippedReason\n      inputs\n      chain\n      measuredInputs\n      constants\n      warnings\n      estimatedCost\n    }\n  }\n": types.TestMetricFormulaDocument,
    "\n  mutation DeleteMetricDefinition($token: String!) {\n    deleteMetricDefinition(token: $token)\n  }\n": types.DeleteMetricDefinitionDocument,
    "\n  query CommandDefinitions($criteria: CommandDefinitionSearchCriteria!) {\n    commandDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        commandKey\n        parameterSchema\n        impact\n        metadata\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.CommandDefinitionsDocument,
    "\n  query DeviceCommandVocabulary($deviceToken: String!) {\n    deviceCommandVocabulary(deviceToken: $deviceToken) {\n      constrained\n      commands {\n        commandKey\n        name\n        description\n        parameterSchema\n      }\n    }\n  }\n": types.DeviceCommandVocabularyDocument,
    "\n  query DeviceLocationDeclaration($deviceToken: String!) {\n    deviceLocationDeclaration(deviceToken: $deviceToken) {\n      declared\n      declaration {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n    }\n  }\n": types.DeviceLocationDeclarationDocument,
    "\n  query DeviceMetricVocabulary($deviceToken: String!) {\n    deviceMetricVocabulary(deviceToken: $deviceToken) {\n      metrics {\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        allowedValues\n        calculated\n      }\n    }\n  }\n": types.DeviceMetricVocabularyDocument,
    "\n  mutation CreateCommandDefinition($request: CommandDefinitionCreateRequest) {\n    createCommandDefinition(request: $request) {\n      id\n      token\n    }\n  }\n": types.CreateCommandDefinitionDocument,
    "\n  mutation UpdateCommandDefinition($token: String!, $request: CommandDefinitionUpdateRequest!) {\n    updateCommandDefinition(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n": types.UpdateCommandDefinitionDocument,
    "\n  mutation DeleteCommandDefinition($token: String!) {\n    deleteCommandDefinition(token: $token)\n  }\n": types.DeleteCommandDefinitionDocument,
    "\n  query DetectionRules($criteria: DetectionRuleSearchCriteria!) {\n    detectionRules(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        definition\n        authoringGraph\n        enabled\n        metadata\n        entityGroupToken\n        entityGroupVersion\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DetectionRulesDocument,
    "\n  query ScopeGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n        memberType\n        activeVersion\n      }\n      pagination { totalRecords }\n    }\n  }\n": types.ScopeGroupsDocument,
    "\n  query EntityGroupVersions($token: String!) {\n    entityGroupVersions(token: $token) {\n      version\n      selector\n      memberType\n      label\n    }\n  }\n": types.EntityGroupVersionsDocument,
    "\n  mutation CreateDetectionRule($request: DetectionRuleCreateRequest!) {\n    createDetectionRule(request: $request) {\n      id\n      token\n    }\n  }\n": types.CreateDetectionRuleDocument,
    "\n  mutation UpdateDetectionRule($token: String!, $request: DetectionRuleUpdateRequest!) {\n    updateDetectionRule(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n": types.UpdateDetectionRuleDocument,
    "\n  mutation DeleteDetectionRule($token: String!) {\n    deleteDetectionRule(token: $token)\n  }\n": types.DeleteDetectionRuleDocument,
    "\n  query CalculatedMetricPlan($profileToken: String!, $version: Int) {\n    calculatedMetricPlan(profileToken: $profileToken, version: $version) {\n      version\n      activeSince\n      calculated {\n        key\n        unit\n        expression\n        dataType\n        minValue\n        maxValue\n        newInVersion\n        changedSinceEarlier\n        nameSharedWithOtherProfiles\n        inputs\n        measuredInputs\n        constants\n      }\n      measured {\n        key\n        dataType\n      }\n    }\n  }\n": types.CalculatedMetricPlanDocument,
    "\n  query EdgeAgents($criteria: EdgeAgentSearchCriteria!) {\n    edgeAgents(criteria: $criteria) {\n      results {\n        gateway {\n          id\n          token\n          name\n          enabled\n        }\n        deviceCount\n        status {\n          version\n          os\n          arch\n          reportedAt\n          overdue\n          backlogEvents\n          backlogBytes\n          droppedEvents\n          commandsEnabled\n          waitingCommands\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.EdgeAgentsDocument,
    "\n  query EntityAttributes($criteria: EntityAttributeSearchCriteria!) {\n    entityAttributes(criteria: $criteria) {\n      results {\n        id\n        entityType\n        scope\n        attrKey\n        valueType\n        value\n        lastUpdated\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": types.EntityAttributesDocument,
    "\n  mutation SetEntityAttribute($request: EntityAttributeSetRequest!) {\n    setEntityAttribute(request: $request) {\n      id\n      scope\n      attrKey\n      valueType\n      value\n    }\n  }\n": types.SetEntityAttributeDocument,
    "\n  mutation DeleteEntityAttribute(\n    $entityType: String!\n    $entity: String!\n    $scope: String!\n    $attrKey: String!\n  ) {\n    deleteEntityAttribute(\n      entityType: $entityType\n      entity: $entity\n      scope: $scope\n      attrKey: $attrKey\n    )\n  }\n": types.DeleteEntityAttributeDocument,
    "\n  mutation ImportFacetValues($rows: [FacetValueImportRow!]!, $dryRun: Boolean!) {\n    importFacetValues(rows: $rows, dryRun: $dryRun) {\n      row\n      memberType\n      token\n      key\n      outcome\n      code\n      message\n    }\n  }\n": types.ImportFacetValuesDocument,
    "\n  query FacetKeys($criteria: FacetKeySearchCriteria!) {\n    facetKeys(criteria: $criteria) {\n      results {\n        id\n        memberType\n        key\n        valueType\n        source\n        values\n        label\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.FacetKeysDocument,
    "\n  mutation SetFacetKey($request: FacetKeySetRequest!) {\n    setFacetKey(request: $request) {\n      memberType\n      key\n    }\n  }\n": types.SetFacetKeyDocument,
    "\n  mutation DeleteFacetKey($memberType: String!, $key: String!) {\n    deleteFacetKey(memberType: $memberType, key: $key)\n  }\n": types.DeleteFacetKeyDocument,
    "\n  query GeoFences($criteria: GeoFenceSearchCriteria!) {\n    geoFences(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        geometry\n        kind\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.GeoFencesDocument,
    "\n  query GeoFenceKinds {\n    geoFenceKinds\n  }\n": types.GeoFenceKindsDocument,
    "\n  query GeoFenceByToken($tokens: [String!]!) {\n    geoFencesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n": types.GeoFenceByTokenDocument,
    "\n  mutation CreateGeoFence($request: GeoFenceCreateRequest!) {\n    createGeoFence(request: $request) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n": types.CreateGeoFenceDocument,
    "\n  mutation UpdateGeoFence($token: String!, $request: GeoFenceUpdateRequest!) {\n    updateGeoFence(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n": types.UpdateGeoFenceDocument,
    "\n  mutation DeleteGeoFence($token: String!) {\n    deleteGeoFence(token: $token)\n  }\n": types.DeleteGeoFenceDocument,
    "\n  query CurrentFenceSetVersion {\n    currentFenceSetVersion\n  }\n": types.CurrentFenceSetVersionDocument,
    "\n  query GeoFenceSetSnapshot($version: Int!, $pagination: PaginationInput!) {\n    geoFenceSetSnapshot(version: $version) {\n      version\n      fences(pagination: $pagination) {\n        results {\n          token\n          geometry\n        }\n        pagination {\n          totalRecords\n        }\n      }\n    }\n  }\n": types.GeoFenceSetSnapshotDocument,
    "\n  query Integrations($criteria: IntegrationSearchCriteria!) {\n    integrations(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.IntegrationsDocument,
    "\n  query IntegrationByToken($token: String!) {\n    integration(token: $token) {\n      id\n      token\n      name\n      description\n      type\n      enabled\n      identity\n      generic\n      linkMetrics\n      tokenIssuedAt\n      undecodedCount\n      lastUndecodedAt\n      lastUndecodedSample\n      lastAuthFailureAt\n      createdAt\n      updatedAt\n      deviceTypes {\n        id\n        token\n        name\n      }\n    }\n  }\n": types.IntegrationByTokenDocument,
    "\n  mutation CreateIntegration($request: IntegrationCreateRequest!) {\n    createIntegration(request: $request) {\n      issuedToken\n      integration {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n    }\n  }\n": types.CreateIntegrationDocument,
    "\n  mutation RotateIntegrationToken($token: String!) {\n    rotateIntegrationToken(token: $token) {\n      issuedToken\n      integration {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n    }\n  }\n": types.RotateIntegrationTokenDocument,
    "\n  mutation UpdateIntegration($token: String!, $request: IntegrationUpdateRequest!) {\n    updateIntegration(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      type\n      enabled\n      identity\n      generic\n      linkMetrics\n      tokenIssuedAt\n      undecodedCount\n      lastUndecodedAt\n      lastUndecodedSample\n      lastAuthFailureAt\n      createdAt\n      updatedAt\n      deviceTypes {\n        id\n        token\n        name\n      }\n    }\n  }\n": types.UpdateIntegrationDocument,
    "\n  mutation DeleteIntegration($token: String!) {\n    deleteIntegration(token: $token)\n  }\n": types.DeleteIntegrationDocument,
    "\n  query UnregisteredIntegrationDevices($criteria: UnregisteredIntegrationDeviceSearchCriteria!) {\n    unregisteredIntegrationDevices(criteria: $criteria) {\n      results {\n        id\n        integration\n        scheme\n        value\n        firstSeen\n        lastSeen\n        count\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.UnregisteredIntegrationDevicesDocument,
    "\n  mutation ClearUnregisteredIntegrationDevices($integration: String!) {\n    clearUnregisteredIntegrationDevices(integration: $integration)\n  }\n": types.ClearUnregisteredIntegrationDevicesDocument,
    "\n  query LocalFrames($criteria: LocalFrameSearchCriteria!) {\n    localFrames(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        revision\n        latitude\n        longitude\n        elevationMeters\n        yawDegrees\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.LocalFramesDocument,
    "\n  query LocalFrameByToken($tokens: [String!]!) {\n    localFramesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      revision\n      latitude\n      longitude\n      elevationMeters\n      yawDegrees\n      createdAt\n    }\n  }\n": types.LocalFrameByTokenDocument,
    "\n  query LocalFrameRevisions($token: String!) {\n    localFrameRevisions(token: $token) {\n      revision\n      createdAt\n      latitude\n      longitude\n      elevationMeters\n      yawDegrees\n    }\n  }\n": types.LocalFrameRevisionsDocument,
    "\n  mutation CreateLocalFrame($request: LocalFrameCreateRequest!) {\n    createLocalFrame(request: $request) {\n      token\n    }\n  }\n": types.CreateLocalFrameDocument,
    "\n  mutation UpdateLocalFrame($token: String!, $request: LocalFrameUpdateRequest!) {\n    updateLocalFrame(token: $token, request: $request) {\n      token\n      revision\n    }\n  }\n": types.UpdateLocalFrameDocument,
    "\n  mutation DeleteLocalFrame($token: String!) {\n    deleteLocalFrame(token: $token)\n  }\n": types.DeleteLocalFrameDocument,
    "\n  query MaintenanceWindows($criteria: MaintenanceWindowSearchCriteria!) {\n    maintenanceWindows(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        timezone\n        slots\n        metadata\n        createdAt\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.MaintenanceWindowsDocument,
    "\n  query MaintenanceWindowByToken($tokens: [String!]!) {\n    maintenanceWindowsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n": types.MaintenanceWindowByTokenDocument,
    "\n  mutation CreateMaintenanceWindow($request: MaintenanceWindowCreateRequest!) {\n    createMaintenanceWindow(request: $request) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n": types.CreateMaintenanceWindowDocument,
    "\n  mutation UpdateMaintenanceWindow($token: String!, $request: MaintenanceWindowUpdateRequest!) {\n    updateMaintenanceWindow(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n": types.UpdateMaintenanceWindowDocument,
    "\n  mutation DeleteMaintenanceWindow($token: String!) {\n    deleteMaintenanceWindow(token: $token)\n  }\n": types.DeleteMaintenanceWindowDocument,
    "\n  query MaintenanceWindowOpening($token: String!, $at: String) {\n    maintenanceWindowOpening(token: $token, at: $at) {\n      found\n      openNow\n      dispatchAfter\n      closes\n    }\n  }\n": types.MaintenanceWindowOpeningDocument,
    "\n  query ProfileDecoder($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      decoder {\n        kind\n        envVersion\n        input\n        document\n        maxReadings\n        estimatedCost\n      }\n      activeProfileVersion {\n        version\n        decoder {\n          kind\n          envVersion\n          input\n          document\n          maxReadings\n          estimatedCost\n        }\n      }\n    }\n  }\n": types.ProfileDecoderDocument,
    "\n  mutation SetDeviceProfileDecoder($profileToken: String!, $document: String!) {\n    setDeviceProfileDecoder(profileToken: $profileToken, document: $document) {\n      token\n      decoder {\n        kind\n        envVersion\n        input\n        document\n        maxReadings\n        estimatedCost\n      }\n    }\n  }\n": types.SetDeviceProfileDecoderDocument,
    "\n  mutation ClearDeviceProfileDecoder($profileToken: String!) {\n    clearDeviceProfileDecoder(profileToken: $profileToken) {\n      token\n    }\n  }\n": types.ClearDeviceProfileDecoderDocument,
    "\n  query TestPayloadDecoder($input: PayloadDecoderTestInput!) {\n    testPayloadDecoder(input: $input) {\n      ok\n      ignored\n      section\n      readings {\n        key\n        value\n      }\n      skipped {\n        key\n        reason\n      }\n      error {\n        reason\n        path\n        message\n        offset\n      }\n      cost\n      vectors {\n        name\n        ok\n        error\n        cost\n      }\n      uplinks\n    }\n  }\n": types.TestPayloadDecoderDocument,
    "\n  query PayloadDecoderFunctions {\n    payloadDecoderFunctions {\n      name\n      signature\n      description\n    }\n  }\n": types.PayloadDecoderFunctionsDocument,
    "\n  query PayloadDecoderHealth($profileToken: String!, $minutes: Int) {\n    payloadDecoderHealth(profileToken: $profileToken, minutes: $minutes) {\n      decoded\n      ignored\n      failed\n      suppressed\n    }\n  }\n": types.PayloadDecoderHealthDocument,
    "\n  query PayloadDecoderSamples($profileToken: String!) {\n    payloadDecoderSamples(profileToken: $profileToken) {\n      id\n      profileVersion\n      createdAt\n      deviceToken\n      reason\n      error\n    }\n  }\n": types.PayloadDecoderSamplesDocument,
    "\n  query ProvisioningProfiles($criteria: ProvisioningProfileSearchCriteria!) {\n    provisioningProfiles(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.ProvisioningProfilesDocument,
    "\n  query ProvisioningProfileByToken($tokens: [String!]!) {\n    provisioningProfilesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      provisionKey\n      strategy\n      credentialType\n      enabled\n      expiresAt\n      maxDevices\n      provisionedDeviceCount\n      secretIssued\n      x509RenewalEnabled\n      x509RenewalGraceSeconds\n      x509RetireOnFirstUse\n      createdAt\n      updatedAt\n      deviceType {\n        id\n        token\n        name\n      }\n      trustAnchor {\n        token\n        name\n      }\n    }\n  }\n": types.ProvisioningProfileByTokenDocument,
    "\n  query ProvisioningProfileRenewalKeyChange($tokens: [String!]!) {\n    provisioningProfilesByToken(tokens: $tokens) {\n      x509RenewalKeyChange\n    }\n  }\n": types.ProvisioningProfileRenewalKeyChangeDocument,
    "\n  mutation SetProvisioningProfileRenewal($token: String!, $input: X509RenewalPolicyInput!) {\n    setProvisioningProfileRenewal(token: $token, input: $input) {\n      x509RenewalEnabled\n      x509RenewalGraceSeconds\n      x509RetireOnFirstUse\n    }\n  }\n": types.SetProvisioningProfileRenewalDocument,
    "\n  mutation CreateProvisioningProfile($request: ProvisioningProfileCreateRequest) {\n    createProvisioningProfile(request: $request) {\n      issuedSecret\n      profile {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n    }\n  }\n": types.CreateProvisioningProfileDocument,
    "\n  mutation RotateProvisioningProfileSecret($token: String!) {\n    rotateProvisioningProfileSecret(token: $token) {\n      issuedSecret\n      profile {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n    }\n  }\n": types.RotateProvisioningProfileSecretDocument,
    "\n  mutation UpdateProvisioningProfile($token: String!, $request: ProvisioningProfileUpdateRequest!) {\n    updateProvisioningProfile(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      provisionKey\n      strategy\n      credentialType\n      enabled\n      expiresAt\n      maxDevices\n      provisionedDeviceCount\n      secretIssued\n      createdAt\n      updatedAt\n      deviceType {\n        id\n        token\n        name\n      }\n      trustAnchor {\n        token\n        name\n      }\n    }\n  }\n": types.UpdateProvisioningProfileDocument,
    "\n  mutation DeleteProvisioningProfile($token: String!) {\n    deleteProvisioningProfile(token: $token)\n  }\n": types.DeleteProvisioningProfileDocument,
    "\n  mutation RevokeProvisionedDevices($profileToken: String!) {\n    revokeProvisionedDevices(profileToken: $profileToken)\n  }\n": types.RevokeProvisionedDevicesDocument,
    "\n  mutation ResetDeviceProvisioning($deviceToken: String!) {\n    resetDeviceProvisioning(deviceToken: $deviceToken)\n  }\n": types.ResetDeviceProvisioningDocument,
    "\n  query EarmarkedDeviceCount($profile: String!) {\n    devices(criteria: { pageNumber: 1, pageSize: 1, expectedProvisioningProfile: $profile }) {\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": types.EarmarkedDeviceCountDocument,
    "\n  query DeviceProvisioning($tokens: [String!]!, $device: String!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      expectedProvisioningProfile {\n        token\n        name\n      }\n    }\n    deviceCredentials(criteria: { pageNumber: 1, pageSize: 100, device: $device }) {\n      results {\n        token\n        enabled\n        provisioningProfile {\n          token\n          name\n        }\n      }\n    }\n  }\n": types.DeviceProvisioningDocument,
    "\n  query DeviceEarmarks($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      expectedProvisioningProfile {\n        token\n        name\n      }\n    }\n  }\n": types.DeviceEarmarksDocument,
    "\n  query EntityRelationships($criteria: EntityRelationshipSearchCriteria!) {\n    entityRelationships(criteria: $criteria) {\n      results {\n        id\n        token\n        sourceType\n        source {\n          id\n          token\n        }\n        targetType\n        target {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.EntityRelationshipsDocument,
    "\n  mutation CreateEntityRelationships($requests: [EntityRelationshipCreateRequest!]!) {\n    createEntityRelationships(requests: $requests) {\n      id\n      token\n    }\n  }\n": types.CreateEntityRelationshipsDocument,
    "\n  mutation RemoveEntityRelationships($tokens: [String!]!) {\n    removeEntityRelationships(tokens: $tokens)\n  }\n": types.RemoveEntityRelationshipsDocument,
    "\n  query DeviceReplacements($criteria: DeviceReplacementSearchCriteria!) {\n    deviceReplacements(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n        retiredCredentialTokens\n        newCredentialToken\n        newCredentialType\n        guarantee\n        confirmationReason\n        openUpdates {\n          ticket\n          podUid\n        }\n        device {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DeviceReplacementsDocument,
    "\n  query DeviceReplacementsPrevious($criteria: DeviceReplacementSearchCriteria!) {\n    deviceReplacements(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n        retiredCredentialTokens\n        newCredentialToken\n        newCredentialType\n        device {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DeviceReplacementsPreviousDocument,
    "\n  mutation ReplaceDevice($request: DeviceReplaceRequest!) {\n    replaceDevice(request: $request) {\n      device {\n        id\n        token\n      }\n      replacement {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n      }\n      newCredential {\n        id\n        token\n        credentialType\n        credentialId\n      }\n      retiredCredentialTokens\n      sessionsEnded\n    }\n  }\n": types.ReplaceDeviceDocument,
    "\n  mutation ReplaceDevicePrevious($request: DeviceReplaceRequest!) {\n    replaceDevice(request: $request) {\n      device {\n        id\n        token\n      }\n      replacement {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n      }\n      newCredential {\n        id\n        token\n        credentialType\n        credentialId\n      }\n      retiredCredentialTokens\n    }\n  }\n": types.ReplaceDevicePreviousDocument,
    "\n  query DeviceReplacementOperation($deviceToken: String!) {\n    deviceReplacementOperation(deviceToken: $deviceToken) {\n      operation\n      actor\n      committed\n      reason\n    }\n  }\n": types.DeviceReplacementOperationDocument,
    "\n  mutation ResumeDeviceReplacement($operation: String!, $request: DeviceReplaceRequest!) {\n    resumeDeviceReplacement(operation: $operation, request: $request) {\n      replacement { id newCredentialToken retiredCredentialTokens }\n      newCredential { id token credentialType credentialId }\n    }\n  }\n": types.ResumeDeviceReplacementDocument,
    "\n  query DeviceTrustAnchors($criteria: DeviceTrustAnchorSearchCriteria!) {\n    deviceTrustAnchors(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        certificatePem\n        fingerprintSha256\n        subject\n        issuer\n        notBefore\n        notAfter\n        enabled\n        credentialCount\n        profileCount\n        createdAt\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DeviceTrustAnchorsDocument,
    "\n  query DeviceTrustAnchorByToken($tokens: [String!]!) {\n    deviceTrustAnchorsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      certificatePem\n      fingerprintSha256\n      subject\n      issuer\n      notBefore\n      notAfter\n      enabled\n      credentialCount\n      profileCount\n      createdAt\n      updatedAt\n    }\n  }\n": types.DeviceTrustAnchorByTokenDocument,
    "\n  mutation CreateDeviceTrustAnchor($request: DeviceTrustAnchorCreateRequest!) {\n    createDeviceTrustAnchor(request: $request) {\n      id\n      token\n      name\n      fingerprintSha256\n      subject\n      notAfter\n      enabled\n    }\n  }\n": types.CreateDeviceTrustAnchorDocument,
    "\n  mutation SetDeviceTrustAnchorEnabled($token: String!, $request: DeviceTrustAnchorUpdateRequest!) {\n    updateDeviceTrustAnchor(token: $token, request: $request) {\n      id\n      token\n      enabled\n    }\n  }\n": types.SetDeviceTrustAnchorEnabledDocument,
    "\n  mutation DeleteDeviceTrustAnchor($token: String!) {\n    deleteDeviceTrustAnchor(token: $token)\n  }\n": types.DeleteDeviceTrustAnchorDocument,
    "\n  query ReviewZone($fenceToken: String!, $geometry: String) {\n    reviewZone(fenceToken: $fenceToken, geometry: $geometry) {\n      geometry\n      geometryDigest\n      frameToken\n      frameId\n      frameRevision\n      fenceSetVersion\n    }\n  }\n": types.ReviewZoneDocument,
    "\n  mutation CreateZone($request: GeoFenceCreateRequest!, $zoneConfirmation: ZoneConfirmation!) {\n    createGeoFence(request: $request, zoneConfirmation: $zoneConfirmation) {\n      token\n    }\n  }\n": types.CreateZoneDocument,
    "\n  mutation UpdateZone($token: String!, $request: GeoFenceUpdateRequest!, $zoneConfirmation: ZoneConfirmation!) {\n    updateGeoFence(token: $token, request: $request, zoneConfirmation: $zoneConfirmation) {\n      token\n    }\n  }\n": types.UpdateZoneDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n"): typeof import('./graphql').AgentProposalsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }\n  }\n"): typeof import('./graphql').AgentProposalDetailDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveAgentProposal($token: String!, $digest: String!) {\n    approveAgentProposal(token: $token, digest: $digest) { token state reasons }\n  }\n"): typeof import('./graphql').ApproveAgentProposalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveShownAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int, $valuesSeen: String) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen, valuesSeen: $valuesSeen) { token state reasons }\n  }\n"): typeof import('./graphql').ApproveShownAgentProposalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RejectAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n"): typeof import('./graphql').RejectAgentProposalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Alarms($criteria: AlarmSearchCriteria!) {\n    alarms(criteria: $criteria) {\n      results {\n        id\n        token\n        originatorType\n        originatorId\n        originatorToken\n        alarmKey\n        metricKey\n        state\n        acknowledged\n        severity\n        raisedTime\n        clearedTime\n        acknowledgedTime\n        acknowledgedBy\n        lastValue\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AlarmsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmsNamed($criteria: AlarmSearchCriteria!) {\n    alarms(criteria: $criteria) {\n      results {\n        id\n        token\n        originatorType\n        originatorId\n        originatorToken\n        alarmKey\n        alarmName\n        originatorName\n        metricKey\n        state\n        acknowledged\n        acknowledgedTime\n        clearedTime\n        severity\n        raisedTime\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AlarmsNamedDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmNames($tokens: [String!]!) {\n    alarmsByToken(tokens: $tokens) {\n      token\n      alarmName\n      originatorName\n    }\n  }\n"): typeof import('./graphql').AlarmNamesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AcknowledgeAlarm($token: String!) {\n    acknowledgeAlarm(token: $token) {\n      id\n    }\n  }\n"): typeof import('./graphql').AcknowledgeAlarmDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AcknowledgeAlarms($tokens: [String!]!) {\n    acknowledgeAlarms(tokens: $tokens) {\n      acknowledged {\n        token\n      }\n      refusals {\n        token\n        code\n        reason\n      }\n    }\n  }\n"): typeof import('./graphql').AcknowledgeAlarmsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ClearAlarm($token: String!) {\n    clearAlarm(token: $token) {\n      id\n    }\n  }\n"): typeof import('./graphql').ClearAlarmDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  subscription AlarmStream(\n    $originatorType: String\n    $originatorToken: String\n    $state: String\n    $severity: String\n    $alarmKey: String\n  ) {\n    alarmStream(\n      originatorType: $originatorType\n      originatorToken: $originatorToken\n      state: $state\n      severity: $severity\n      alarmKey: $alarmKey\n    ) {\n      eventType\n      alarmToken\n      originatorType\n      originatorId\n      originatorToken\n      alarmKey\n      metricKey\n      state\n      severity\n      previousSeverity\n      acknowledged\n      acknowledgedBy\n      lastValue\n      raisedTime\n      occurredTime\n    }\n  }\n"): typeof import('./graphql').AlarmStreamDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Areas($criteria: AreaSearchCriteria!) {\n    areas(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        createdAt\n        updatedAt\n        areaType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AreasDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AreaByToken($tokens: [String!]!) {\n    areasByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').AreaByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateArea($request: AreaCreateRequest) {\n    createArea(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').CreateAreaDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateArea($token: String!, $request: AreaUpdateRequest!, $expectedUpdatedAt: String) {\n    updateArea(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      areaType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').UpdateAreaDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteArea($token: String!) {\n    deleteArea(token: $token)\n  }\n"): typeof import('./graphql').DeleteAreaDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AreaTypes($criteria: AreaTypeSearchCriteria!) {\n    areaTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AreaTypesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AreaTypeByToken($tokens: [String!]!) {\n    areaTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').AreaTypeByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateAreaType($request: AreaTypeCreateRequest) {\n    createAreaType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').CreateAreaTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateAreaType($token: String!, $request: AreaTypeUpdateRequest!) {\n    updateAreaType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').UpdateAreaTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteAreaType($token: String!) {\n    deleteAreaType(token: $token)\n  }\n"): typeof import('./graphql').DeleteAreaTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Assets($criteria: AssetSearchCriteria!) {\n    assets(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        properties\n        createdAt\n        updatedAt\n        assetType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AssetsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AssetByToken($tokens: [String!]!) {\n    assetsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').AssetByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateAsset($request: AssetCreateRequest) {\n    createAsset(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').CreateAssetDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateAsset($token: String!, $request: AssetUpdateRequest!, $expectedUpdatedAt: String) {\n    updateAsset(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      properties\n      createdAt\n      updatedAt\n      assetType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').UpdateAssetDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteAsset($token: String!) {\n    deleteAsset(token: $token)\n  }\n"): typeof import('./graphql').DeleteAssetDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AssetTypes($criteria: AssetTypeSearchCriteria!) {\n    assetTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        propertySchema\n        activeVersion\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AssetTypesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AssetTypeByToken($tokens: [String!]!) {\n    assetTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n"): typeof import('./graphql').AssetTypeByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateAssetType($request: AssetTypeCreateRequest) {\n    createAssetType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n"): typeof import('./graphql').CreateAssetTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateAssetType($token: String!, $request: AssetTypeUpdateRequest!) {\n    updateAssetType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      propertySchema\n      activeVersion\n      createdAt\n    }\n  }\n"): typeof import('./graphql').UpdateAssetTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteAssetType($token: String!) {\n    deleteAssetType(token: $token)\n  }\n"): typeof import('./graphql').DeleteAssetTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AssetParent($token: String!) {\n    assetParent(token: $token) {\n      id\n      token\n      name\n    }\n  }\n"): typeof import('./graphql').AssetParentDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AssetAncestors($token: String!) {\n    assetAncestors(token: $token) {\n      id\n      token\n      name\n    }\n  }\n"): typeof import('./graphql').AssetAncestorsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AssetChildren($parentToken: String, $pagination: PaginationInput!) {\n    assetChildren(parentToken: $parentToken, pagination: $pagination) {\n      results {\n        id\n        token\n        name\n        assetType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AssetChildrenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetAssetParent($childToken: String!, $parentToken: String!) {\n    setAssetParent(childToken: $childToken, parentToken: $parentToken) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').SetAssetParentDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ClearAssetParent($childToken: String!) {\n    clearAssetParent(childToken: $childToken)\n  }\n"): typeof import('./graphql').ClearAssetParentDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AssetTypeVersions($token: String!) {\n    assetTypeVersions(token: $token) {\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n      propertySchema\n    }\n  }\n"): typeof import('./graphql').AssetTypeVersionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ActiveAssetTypeVersion($token: String!) {\n    activeAssetTypeVersion(token: $token) {\n      version\n      label\n      publishedAt\n      propertySchema\n    }\n  }\n"): typeof import('./graphql').ActiveAssetTypeVersionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PublishAssetType($token: String!, $label: String, $description: String) {\n    publishAssetType(token: $token, label: $label, description: $description) {\n      version\n    }\n  }\n"): typeof import('./graphql').PublishAssetTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RollbackAssetType($token: String!, $version: Int!) {\n    rollbackAssetType(token: $token, version: $version) {\n      token\n      activeVersion\n    }\n  }\n"): typeof import('./graphql').RollbackAssetTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AuditEvents($criteria: AuditEventSearchCriteria!) {\n    auditEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        category\n        actor\n        operation\n        tableName\n        entityPk\n        entityLabel\n        rowsAffected\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AuditEventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AutomationReviews($criteria: AutomationReviewSearchCriteria!) {\n    automationReviews(criteria: $criteria) {\n      results { token profileToken ruleToken kind state outcome createdBy createdAt approvedAt }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n"): typeof import('./graphql').AutomationReviewsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AutomationReviewDetail($token: String!) {\n    automationReview(token: $token) {\n      consumedVersion token profileToken ruleToken kind state outcome reviewDigest draftDigest baselineDigest baselineVersion\n      createdBy createdAt requiredApprovals approvedAt expiresAt decidedBy decidedAt note draftAuthors reasons deviceTokens\n      profileChanges { area key change automation }\n      approvals { principal approvedAt policyRevision }\n      windows { role start end }\n      shiftWindowSeconds expectationInputs { window name expect }\n      fidelity { status reasons label }\n      expectations { index name window verdict baseline reason baselineReason evidence { device at value spanSeconds } }\n      windowResults {\n        role start end leadInStart stream firstSeq lastSeq inputDigest degraded changesTruncated\n        counts { unchanged added removed shifted contentChanged }\n        devices { device readings { key count } versions { key count } stateBase stateDraft divergence lateBase lateDraft first last }\n        changes {\n          kind device subject discriminator baseAt draftAt shiftSeconds contentChanged afterDivergence\n          baseContent { severity payload relativeExpirySeconds expiryLabel configDigest bodyDigest method }\n          draftContent { severity payload relativeExpirySeconds expiryLabel configDigest bodyDigest method }\n          reading { device at value spanSeconds }\n        }\n      }\n      inputDigest resultDigest engineBuild result matchesCurrentDraft\n    }\n  }\n"): typeof import('./graphql').AutomationReviewDetailDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RunAutomationReview($input: RunAutomationReviewInput!) {\n    runAutomationReview(input: $input) { token }\n  }\n"): typeof import('./graphql').RunAutomationReviewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveAutomationReview($token: String!, $digest: String!) {\n    approveAutomationReview(token: $token, digest: $digest) { token state }\n  }\n"): typeof import('./graphql').ApproveAutomationReviewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RejectAutomationReview($token: String!, $note: String) {\n    rejectAutomationReview(token: $token, note: $note) { token state }\n  }\n"): typeof import('./graphql').RejectAutomationReviewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AutomationReviewPolicy($profileToken: String!) {\n    automationReviewPolicy(profileToken: $profileToken) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n"): typeof import('./graphql').AutomationReviewPolicyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetAutomationReviewPolicy($profileToken: String!, $settings: AutomationReviewPolicyInput!) {\n    setAutomationReviewPolicy(profileToken: $profileToken, settings: $settings) { applied policy { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } } }\n  }\n"): typeof import('./graphql').SetAutomationReviewPolicyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveAutomationReviewPolicyChange($token: String!) {\n    approveAutomationReviewPolicyChange(token: $token) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n"): typeof import('./graphql').ApproveAutomationReviewPolicyChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CancelAutomationReviewPolicyChange($token: String!) {\n    cancelAutomationReviewPolicyChange(token: $token) { profileToken effective { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } revision updatedBy updatedAt pendingChange { token proposed { required requiredApprovals allowSelfApproval approvalTtlSeconds stepUpMaxAgeSeconds } proposedBy proposedAt effectiveAt state decidedBy decidedAt } }\n  }\n"): typeof import('./graphql').CancelAutomationReviewPolicyChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AutomationReviewBreakGlass($profileToken: String!) {\n    automationReviewBreakGlass(profileToken: $profileToken) { action target reason actor at }\n  }\n"): typeof import('./graphql').AutomationReviewBreakGlassDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query MemberNames($tokens: [String!]!, $device: Boolean!, $asset: Boolean!, $area: Boolean!, $customer: Boolean!) {\n    devicesByToken(tokens: $tokens) @include(if: $device) {\n      token\n      name\n    }\n    assetsByToken(tokens: $tokens) @include(if: $asset) {\n      token\n      name\n    }\n    areasByToken(tokens: $tokens) @include(if: $area) {\n      token\n      name\n    }\n    customersByToken(tokens: $tokens) @include(if: $customer) {\n      token\n      name\n    }\n  }\n"): typeof import('./graphql').MemberNamesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PreviewSelector($memberType: String!, $selector: String!, $pagination: PaginationInput!) {\n    previewSelector(memberType: $memberType, selector: $selector, pagination: $pagination) {\n      valid\n      error\n      members {\n        results {\n          id\n          token\n        }\n        pagination {\n          pageStart\n          pageEnd\n          totalRecords\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').PreviewSelectorDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DynamicGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        memberType\n        membershipMode\n        selector\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DynamicGroupsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GroupMembers($tokens: [String!]!, $pagination: PaginationInput!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      memberType\n      members(pagination: $pagination) {\n        results {\n          id\n          token\n        }\n        pagination {\n          pageStart\n          pageEnd\n          totalRecords\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').GroupMembersDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BuildingsOn {\n    buildingsByToken(tokens: []) {\n      token\n    }\n  }\n"): typeof import('./graphql').BuildingsOnDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeProposal($token: String!) {\n    agentProposal(token: $token) {\n      resultRef\n      bulkChange { name kind change contractDigest maxPostsPerSecond failureThreshold ambiguityThreshold settleDeadlineSeconds currentValues { digest changed values { value valueType deviceCount } } }\n    }\n  }\n"): typeof import('./graphql').BulkChangeProposalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceCredentials($criteria: DeviceCredentialSearchCriteria!) {\n    deviceCredentials(criteria: $criteria) {\n      results {\n        id\n        token\n        credentialType\n        credentialId\n        enabled\n        expiresAt\n        createdAt\n        certificate {\n          fingerprintSha256\n          subjectCn\n          serialHex\n          notAfter\n          trustAnchor {\n            token\n            name\n            enabled\n          }\n        }\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceCredentialsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDeviceCredential($request: DeviceCredentialCreateRequest) {\n    createDeviceCredential(request: $request) {\n      id\n      token\n      credentialType\n      credentialId\n      enabled\n      expiresAt\n      certificate {\n        fingerprintSha256\n        subjectCn\n        notAfter\n      }\n    }\n  }\n"): typeof import('./graphql').CreateDeviceCredentialDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateDeviceCredential($token: String!, $request: DeviceCredentialUpdateRequest!) {\n    updateDeviceCredential(token: $token, request: $request) {\n      id\n      token\n      credentialType\n      credentialId\n      enabled\n    }\n  }\n"): typeof import('./graphql').UpdateDeviceCredentialDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteDeviceCredential($token: String!) {\n    deleteDeviceCredential(token: $token)\n  }\n"): typeof import('./graphql').DeleteDeviceCredentialDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Customers($criteria: CustomerSearchCriteria!) {\n    customers(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metadata\n        createdAt\n        updatedAt\n        customerType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').CustomersDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CustomerByToken($tokens: [String!]!) {\n    customersByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').CustomerByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CustomerNames($tokens: [String!]!) {\n    customersByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n"): typeof import('./graphql').CustomerNamesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateCustomer($request: CustomerCreateRequest) {\n    createCustomer(request: $request) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').CreateCustomerDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateCustomer($token: String!, $request: CustomerUpdateRequest!, $expectedUpdatedAt: String) {\n    updateCustomer(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      metadata\n      createdAt\n      updatedAt\n      customerType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').UpdateCustomerDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteCustomer($token: String!) {\n    deleteCustomer(token: $token)\n  }\n"): typeof import('./graphql').DeleteCustomerDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CustomerTypes($criteria: CustomerTypeSearchCriteria!) {\n    customerTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').CustomerTypesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CustomerTypeByToken($tokens: [String!]!) {\n    customerTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').CustomerTypeByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateCustomerType($request: CustomerTypeCreateRequest) {\n    createCustomerType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').CreateCustomerTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateCustomerType($token: String!, $request: CustomerTypeUpdateRequest!) {\n    updateCustomerType(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').UpdateCustomerTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteCustomerType($token: String!) {\n    deleteCustomerType(token: $token)\n  }\n"): typeof import('./graphql').DeleteCustomerTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceConfiguration($deviceToken: String!) {\n    deviceConfiguration(deviceToken: $deviceToken) {\n      desired {\n        revision\n        digest\n        document\n        createdAt\n        actor\n      }\n      reported {\n        revision\n        digest\n        status\n        errors\n        reportedAt\n        lastSyncAt\n      }\n      pending\n      stale\n      undeclared\n      invalid\n    }\n  }\n"): typeof import('./graphql').DeviceConfigurationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceConfigurationSummary($deviceToken: String!) {\n    deviceConfiguration(deviceToken: $deviceToken) {\n      pending\n      desired {\n        revision\n        createdAt\n      }\n      reported {\n        status\n        reportedAt\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceConfigurationSummaryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceConfigurationRevisions($deviceToken: String!, $pagination: PaginationInput!) {\n    deviceConfigurationRevisions(deviceToken: $deviceToken, pagination: $pagination) {\n      results {\n        revision\n        digest\n        document\n        createdAt\n        actor\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceConfigurationRevisionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceConfigurationDeclaration($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      deviceType {\n        token\n        profile {\n          token\n          activeProfileVersion {\n            version\n            configurationDeclaration {\n              key\n              valueType\n              description\n            }\n          }\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceConfigurationDeclarationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RestoreDeviceConfiguration($deviceToken: String!, $revision: Int!) {\n    restoreDeviceConfiguration(deviceToken: $deviceToken, revision: $revision) {\n      desired {\n        revision\n      }\n    }\n  }\n"): typeof import('./graphql').RestoreDeviceConfigurationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CopyDeviceConfiguration($fromDeviceToken: String!, $toDeviceToken: String!, $fromRevision: Int) {\n    copyDeviceConfiguration(\n      fromDeviceToken: $fromDeviceToken\n      toDeviceToken: $toDeviceToken\n      fromRevision: $fromRevision\n    ) {\n      desired {\n        revision\n      }\n    }\n  }\n"): typeof import('./graphql').CopyDeviceConfigurationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ProfileConfigurationDeclaration($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      configurationDeclaration {\n        key\n        valueType\n        description\n      }\n    }\n  }\n"): typeof import('./graphql').ProfileConfigurationDeclarationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetDeviceProfileConfigurationDeclaration($token: String!, $keys: [ConfigurationKeyInput!]!) {\n    setDeviceProfileConfigurationDeclaration(token: $token, keys: $keys) {\n      token\n      configurationDeclaration {\n        key\n        valueType\n        description\n      }\n    }\n  }\n"): typeof import('./graphql').SetDeviceProfileConfigurationDeclarationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Devices($criteria: DeviceSearchCriteria!) {\n    devices(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        externalId\n        metadata\n        createdAt\n        enabled\n        disabledAt\n        deviceType {\n          id\n          token\n          name\n          icon\n          backgroundColor\n          foregroundColor\n          borderColor\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DevicesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DevicesByTokenRows($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').DevicesByTokenRowsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceNames($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n"): typeof import('./graphql').DeviceNamesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceByToken($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      externalId\n      aliases {\n        scheme\n        value\n      }\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      gateway {\n        token\n        name\n      }\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceInstalledPosition($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      installedPosition {\n        latitude\n        longitude\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceInstalledPositionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceESIM($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      esim {\n        eid\n        iccid\n        activeProfile\n        connectivityProvider\n        source\n        observedAt\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceEsimDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SeedDeviceEsim($request: DeviceESIMSeedRequest!) {\n    seedDeviceEsim(request: $request)\n  }\n"): typeof import('./graphql').SeedDeviceEsimDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceTokenQuarantine($token: String!) {\n    deviceTokenQuarantine(token: $token) {\n      quarantined\n    }\n  }\n"): typeof import('./graphql').DeviceTokenQuarantineDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDevice($request: DeviceCreateRequest) {\n    createDevice(request: $request) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').CreateDeviceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDevices($request: DeviceBulkCreateRequest!) {\n    createDevices(request: $request) {\n      id\n      token\n      name\n    }\n  }\n"): typeof import('./graphql').CreateDevicesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ImportDevices($rows: [DeviceImportRow!]!, $mode: DeviceImportMode!, $dryRun: Boolean!) {\n    importDevices(rows: $rows, mode: $mode, dryRun: $dryRun) {\n      dryRun\n      created\n      exists\n      conflict\n      invalid\n      refused\n      rows {\n        row\n        token\n        outcome\n        code\n        message\n      }\n    }\n  }\n"): typeof import('./graphql').ImportDevicesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateDevice($token: String!, $request: DeviceUpdateRequest!, $breakGlassReason: String) {\n    updateDevice(token: $token, request: $request, breakGlassReason: $breakGlassReason) {\n      id\n      token\n      name\n      description\n      externalId\n      metadata\n      createdAt\n      enabled\n      disabledAt\n      deviceType {\n        id\n        token\n        name\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n      }\n    }\n  }\n"): typeof import('./graphql').UpdateDeviceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceGateway($tokens: [String!]!, $pagination: PaginationInput!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      gateway {\n        token\n        name\n        enabled\n      }\n      children(pagination: $pagination) {\n        results {\n          token\n          name\n          enabled\n        }\n        pagination {\n          totalRecords\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceGatewayDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AssignDeviceGateway($deviceToken: String!, $gatewayToken: String!) {\n    assignDeviceGateway(deviceToken: $deviceToken, gatewayToken: $gatewayToken) {\n      token\n    }\n  }\n"): typeof import('./graphql').AssignDeviceGatewayDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ClearDeviceGateway($deviceToken: String!) {\n    clearDeviceGateway(deviceToken: $deviceToken) {\n      token\n    }\n  }\n"): typeof import('./graphql').ClearDeviceGatewayDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteDevice($token: String!) {\n    deleteDevice(token: $token)\n  }\n"): typeof import('./graphql').DeleteDeviceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceTypes($criteria: DeviceTypeSearchCriteria!) {\n    deviceTypes(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        manufacturer\n        model\n        metadata\n        profile {\n          token\n          name\n          category\n        }\n        maintenanceWindow {\n          token\n          name\n          timezone\n        }\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceTypesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceTypeByToken($tokens: [String!]!) {\n    deviceTypesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n"): typeof import('./graphql').DeviceTypeByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDeviceType($request: DeviceTypeCreateRequest) {\n    createDeviceType(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n"): typeof import('./graphql').CreateDeviceTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateDeviceType($token: String!, $request: DeviceTypeUpdateRequest!, $breakGlassReason: String) {\n    updateDeviceType(token: $token, request: $request, breakGlassReason: $breakGlassReason) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      manufacturer\n      model\n      metadata\n      profile {\n        token\n        name\n        category\n      }\n      maintenanceWindow {\n        token\n        name\n        timezone\n      }\n      createdAt\n    }\n  }\n"): typeof import('./graphql').UpdateDeviceTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteDeviceType($token: String!) {\n    deleteDeviceType(token: $token)\n  }\n"): typeof import('./graphql').DeleteDeviceTypeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EntityGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        icon\n        backgroundColor\n        foregroundColor\n        borderColor\n        imageUrl\n        metadata\n        createdAt\n        updatedAt\n        memberType\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').EntityGroupsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EntityGroupByToken($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n"): typeof import('./graphql').EntityGroupByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateEntityGroup($request: EntityGroupCreateRequest) {\n    createEntityGroup(request: $request) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n"): typeof import('./graphql').CreateEntityGroupDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateEntityGroup(\n    $token: String!\n    $request: EntityGroupUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateEntityGroup(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      id\n      token\n      name\n      description\n      icon\n      backgroundColor\n      foregroundColor\n      borderColor\n      imageUrl\n      metadata\n      createdAt\n      updatedAt\n      memberType\n    }\n  }\n"): typeof import('./graphql').UpdateEntityGroupDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteEntityGroup($token: String!) {\n    deleteEntityGroup(token: $token)\n  }\n"): typeof import('./graphql').DeleteEntityGroupDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GroupAccess($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      memberType\n      membershipMode\n      activeVersion\n      accessScope\n    }\n  }\n"): typeof import('./graphql').GroupAccessDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetEntityGroupAccessScope($token: String!, $enabled: Boolean!) {\n    setEntityGroupAccessScope(token: $token, enabled: $enabled) {\n      token\n      memberType\n      membershipMode\n      activeVersion\n      accessScope\n    }\n  }\n"): typeof import('./graphql').SetEntityGroupAccessScopeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PublishEntityGroup($token: String!, $expectedActiveVersion: Int) {\n    publishEntityGroup(token: $token, expectedActiveVersion: $expectedActiveVersion) {\n      version\n    }\n  }\n"): typeof import('./graphql').PublishEntityGroupDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AccessScopeGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n      }\n    }\n  }\n"): typeof import('./graphql').AccessScopeGroupsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GroupNames($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      name\n    }\n  }\n"): typeof import('./graphql').GroupNamesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceGroupTargets($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n        membershipMode\n        activeVersion\n      }\n      pagination { totalRecords }\n    }\n  }\n"): typeof import('./graphql').DeviceGroupTargetsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceProfiles($criteria: DeviceProfileSearchCriteria!) {\n    deviceProfiles(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        category\n        activeVersion\n        deviceTypeCount\n        metadata\n        location {\n          expectedAccuracyMeters\n          expectedUpdateIntervalSeconds\n        }\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceProfilesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceProfileByToken($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n"): typeof import('./graphql').DeviceProfileByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceProfilePublishedVocabulary($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      activeProfileVersion {\n        version\n        metrics {\n          metricKey\n          dataType\n          unit\n          calculated\n        }\n        commands {\n          commandKey\n          name\n          description\n          parameterSchema\n          impact\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceProfilePublishedVocabularyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDeviceProfile($request: DeviceProfileCreateRequest) {\n    createDeviceProfile(request: $request) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n"): typeof import('./graphql').CreateDeviceProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateDeviceProfile($token: String!, $request: DeviceProfileUpdateRequest!) {\n    updateDeviceProfile(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      category\n      activeVersion\n      deviceTypeCount\n      metadata\n      location {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n      createdAt\n    }\n  }\n"): typeof import('./graphql').UpdateDeviceProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RenameDeviceProfile($token: String!, $newToken: String!) {\n    renameDeviceProfile(token: $token, newToken: $newToken) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').RenameDeviceProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteDeviceProfile($token: String!) {\n    deleteDeviceProfile(token: $token)\n  }\n"): typeof import('./graphql').DeleteDeviceProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceProfileVersions($token: String!) {\n    deviceProfileVersions(token: $token) {\n      automationReviewToken\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n    }\n  }\n"): typeof import('./graphql').DeviceProfileVersionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceProfileThingModel($token: String!, $offset: Int) {\n    deviceProfileVersions(token: $token, limit: 1, offset: $offset) {\n      version\n      thingModel\n    }\n  }\n"): typeof import('./graphql').DeviceProfileThingModelDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FacetValues($facet: DeviceFacet!) {\n    facetValues(facet: $facet)\n  }\n"): typeof import('./graphql').FacetValuesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PublishDeviceProfile($token: String!, $label: String, $description: String, $automationReviewToken: String) {\n    publishDeviceProfile(token: $token, label: $label, description: $description, automationReviewToken: $automationReviewToken) {\n      version\n    }\n  }\n"): typeof import('./graphql').PublishDeviceProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RollbackDeviceProfile($token: String!, $version: Int!, $breakGlassReason: String) {\n    rollbackDeviceProfile(token: $token, version: $version, breakGlassReason: $breakGlassReason) {\n      token\n      activeVersion\n    }\n  }\n"): typeof import('./graphql').RollbackDeviceProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query MetricDefinitions($criteria: MetricDefinitionSearchCriteria!) {\n    metricDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        enum\n        descriptor\n        metadata\n        expression\n        calculated\n        historyOnly\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').MetricDefinitionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query MetricDefinitionsLegacy($criteria: MetricDefinitionSearchCriteria!) {\n    metricDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        enum\n        descriptor\n        metadata\n        expression\n        calculated\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').MetricDefinitionsLegacyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query LiveAveragesEnabled {\n    liveAveragesEnabled\n  }\n"): typeof import('./graphql').LiveAveragesEnabledDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateMetricDefinition($request: MetricDefinitionCreateRequest) {\n    createMetricDefinition(request: $request) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').CreateMetricDefinitionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateMetricDefinition($token: String!, $request: MetricDefinitionUpdateRequest!) {\n    updateMetricDefinition(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').UpdateMetricDefinitionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TestMetricFormula(\n    $profileToken: String!\n    $expression: String!\n    $dataType: String!\n    $metricKey: String\n    $minValue: Float\n    $maxValue: Float\n    $sample: [MetricValueInput!]!\n    $constants: [MetricValueInput!]\n  ) {\n    testMetricFormula(\n      profileToken: $profileToken\n      expression: $expression\n      dataType: $dataType\n      metricKey: $metricKey\n      minValue: $minValue\n      maxValue: $maxValue\n      sample: $sample\n      constants: $constants\n    ) {\n      compileError\n      value\n      skippedReason\n      inputs\n      chain\n      measuredInputs\n      constants\n      warnings\n      estimatedCost\n    }\n  }\n"): typeof import('./graphql').TestMetricFormulaDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteMetricDefinition($token: String!) {\n    deleteMetricDefinition(token: $token)\n  }\n"): typeof import('./graphql').DeleteMetricDefinitionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandDefinitions($criteria: CommandDefinitionSearchCriteria!) {\n    commandDefinitions(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        commandKey\n        parameterSchema\n        impact\n        metadata\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').CommandDefinitionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceCommandVocabulary($deviceToken: String!) {\n    deviceCommandVocabulary(deviceToken: $deviceToken) {\n      constrained\n      commands {\n        commandKey\n        name\n        description\n        parameterSchema\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceCommandVocabularyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceLocationDeclaration($deviceToken: String!) {\n    deviceLocationDeclaration(deviceToken: $deviceToken) {\n      declared\n      declaration {\n        expectedAccuracyMeters\n        expectedUpdateIntervalSeconds\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceLocationDeclarationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceMetricVocabulary($deviceToken: String!) {\n    deviceMetricVocabulary(deviceToken: $deviceToken) {\n      metrics {\n        metricKey\n        dataType\n        unit\n        minValue\n        maxValue\n        allowedValues\n        calculated\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceMetricVocabularyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateCommandDefinition($request: CommandDefinitionCreateRequest) {\n    createCommandDefinition(request: $request) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').CreateCommandDefinitionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateCommandDefinition($token: String!, $request: CommandDefinitionUpdateRequest!) {\n    updateCommandDefinition(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').UpdateCommandDefinitionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteCommandDefinition($token: String!) {\n    deleteCommandDefinition(token: $token)\n  }\n"): typeof import('./graphql').DeleteCommandDefinitionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DetectionRules($criteria: DetectionRuleSearchCriteria!) {\n    detectionRules(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        definition\n        authoringGraph\n        enabled\n        metadata\n        entityGroupToken\n        entityGroupVersion\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DetectionRulesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ScopeGroups($criteria: EntityGroupSearchCriteria!) {\n    entityGroups(criteria: $criteria) {\n      results {\n        token\n        name\n        memberType\n        activeVersion\n      }\n      pagination { totalRecords }\n    }\n  }\n"): typeof import('./graphql').ScopeGroupsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EntityGroupVersions($token: String!) {\n    entityGroupVersions(token: $token) {\n      version\n      selector\n      memberType\n      label\n    }\n  }\n"): typeof import('./graphql').EntityGroupVersionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDetectionRule($request: DetectionRuleCreateRequest!) {\n    createDetectionRule(request: $request) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').CreateDetectionRuleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateDetectionRule($token: String!, $request: DetectionRuleUpdateRequest!) {\n    updateDetectionRule(token: $token, request: $request) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').UpdateDetectionRuleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteDetectionRule($token: String!) {\n    deleteDetectionRule(token: $token)\n  }\n"): typeof import('./graphql').DeleteDetectionRuleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CalculatedMetricPlan($profileToken: String!, $version: Int) {\n    calculatedMetricPlan(profileToken: $profileToken, version: $version) {\n      version\n      activeSince\n      calculated {\n        key\n        unit\n        expression\n        dataType\n        minValue\n        maxValue\n        newInVersion\n        changedSinceEarlier\n        nameSharedWithOtherProfiles\n        inputs\n        measuredInputs\n        constants\n      }\n      measured {\n        key\n        dataType\n      }\n    }\n  }\n"): typeof import('./graphql').CalculatedMetricPlanDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EdgeAgents($criteria: EdgeAgentSearchCriteria!) {\n    edgeAgents(criteria: $criteria) {\n      results {\n        gateway {\n          id\n          token\n          name\n          enabled\n        }\n        deviceCount\n        status {\n          version\n          os\n          arch\n          reportedAt\n          overdue\n          backlogEvents\n          backlogBytes\n          droppedEvents\n          commandsEnabled\n          waitingCommands\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').EdgeAgentsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EntityAttributes($criteria: EntityAttributeSearchCriteria!) {\n    entityAttributes(criteria: $criteria) {\n      results {\n        id\n        entityType\n        scope\n        attrKey\n        valueType\n        value\n        lastUpdated\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').EntityAttributesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetEntityAttribute($request: EntityAttributeSetRequest!) {\n    setEntityAttribute(request: $request) {\n      id\n      scope\n      attrKey\n      valueType\n      value\n    }\n  }\n"): typeof import('./graphql').SetEntityAttributeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteEntityAttribute(\n    $entityType: String!\n    $entity: String!\n    $scope: String!\n    $attrKey: String!\n  ) {\n    deleteEntityAttribute(\n      entityType: $entityType\n      entity: $entity\n      scope: $scope\n      attrKey: $attrKey\n    )\n  }\n"): typeof import('./graphql').DeleteEntityAttributeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ImportFacetValues($rows: [FacetValueImportRow!]!, $dryRun: Boolean!) {\n    importFacetValues(rows: $rows, dryRun: $dryRun) {\n      row\n      memberType\n      token\n      key\n      outcome\n      code\n      message\n    }\n  }\n"): typeof import('./graphql').ImportFacetValuesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FacetKeys($criteria: FacetKeySearchCriteria!) {\n    facetKeys(criteria: $criteria) {\n      results {\n        id\n        memberType\n        key\n        valueType\n        source\n        values\n        label\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').FacetKeysDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetFacetKey($request: FacetKeySetRequest!) {\n    setFacetKey(request: $request) {\n      memberType\n      key\n    }\n  }\n"): typeof import('./graphql').SetFacetKeyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteFacetKey($memberType: String!, $key: String!) {\n    deleteFacetKey(memberType: $memberType, key: $key)\n  }\n"): typeof import('./graphql').DeleteFacetKeyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GeoFences($criteria: GeoFenceSearchCriteria!) {\n    geoFences(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        geometry\n        kind\n        metadata\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').GeoFencesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GeoFenceKinds {\n    geoFenceKinds\n  }\n"): typeof import('./graphql').GeoFenceKindsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GeoFenceByToken($tokens: [String!]!) {\n    geoFencesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').GeoFenceByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateGeoFence($request: GeoFenceCreateRequest!) {\n    createGeoFence(request: $request) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').CreateGeoFenceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateGeoFence($token: String!, $request: GeoFenceUpdateRequest!) {\n    updateGeoFence(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      geometry\n      kind\n      metadata\n      createdAt\n    }\n  }\n"): typeof import('./graphql').UpdateGeoFenceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteGeoFence($token: String!) {\n    deleteGeoFence(token: $token)\n  }\n"): typeof import('./graphql').DeleteGeoFenceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CurrentFenceSetVersion {\n    currentFenceSetVersion\n  }\n"): typeof import('./graphql').CurrentFenceSetVersionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GeoFenceSetSnapshot($version: Int!, $pagination: PaginationInput!) {\n    geoFenceSetSnapshot(version: $version) {\n      version\n      fences(pagination: $pagination) {\n        results {\n          token\n          geometry\n        }\n        pagination {\n          totalRecords\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').GeoFenceSetSnapshotDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Integrations($criteria: IntegrationSearchCriteria!) {\n    integrations(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').IntegrationsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IntegrationByToken($token: String!) {\n    integration(token: $token) {\n      id\n      token\n      name\n      description\n      type\n      enabled\n      identity\n      generic\n      linkMetrics\n      tokenIssuedAt\n      undecodedCount\n      lastUndecodedAt\n      lastUndecodedSample\n      lastAuthFailureAt\n      createdAt\n      updatedAt\n      deviceTypes {\n        id\n        token\n        name\n      }\n    }\n  }\n"): typeof import('./graphql').IntegrationByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateIntegration($request: IntegrationCreateRequest!) {\n    createIntegration(request: $request) {\n      issuedToken\n      integration {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').CreateIntegrationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RotateIntegrationToken($token: String!) {\n    rotateIntegrationToken(token: $token) {\n      issuedToken\n      integration {\n        id\n        token\n        name\n        description\n        type\n        enabled\n        identity\n        generic\n        linkMetrics\n        tokenIssuedAt\n        undecodedCount\n        lastUndecodedAt\n        lastUndecodedSample\n        lastAuthFailureAt\n        createdAt\n        updatedAt\n        deviceTypes {\n          id\n          token\n          name\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').RotateIntegrationTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateIntegration($token: String!, $request: IntegrationUpdateRequest!) {\n    updateIntegration(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      type\n      enabled\n      identity\n      generic\n      linkMetrics\n      tokenIssuedAt\n      undecodedCount\n      lastUndecodedAt\n      lastUndecodedSample\n      lastAuthFailureAt\n      createdAt\n      updatedAt\n      deviceTypes {\n        id\n        token\n        name\n      }\n    }\n  }\n"): typeof import('./graphql').UpdateIntegrationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteIntegration($token: String!) {\n    deleteIntegration(token: $token)\n  }\n"): typeof import('./graphql').DeleteIntegrationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query UnregisteredIntegrationDevices($criteria: UnregisteredIntegrationDeviceSearchCriteria!) {\n    unregisteredIntegrationDevices(criteria: $criteria) {\n      results {\n        id\n        integration\n        scheme\n        value\n        firstSeen\n        lastSeen\n        count\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').UnregisteredIntegrationDevicesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ClearUnregisteredIntegrationDevices($integration: String!) {\n    clearUnregisteredIntegrationDevices(integration: $integration)\n  }\n"): typeof import('./graphql').ClearUnregisteredIntegrationDevicesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query LocalFrames($criteria: LocalFrameSearchCriteria!) {\n    localFrames(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        revision\n        latitude\n        longitude\n        elevationMeters\n        yawDegrees\n        createdAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').LocalFramesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query LocalFrameByToken($tokens: [String!]!) {\n    localFramesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      revision\n      latitude\n      longitude\n      elevationMeters\n      yawDegrees\n      createdAt\n    }\n  }\n"): typeof import('./graphql').LocalFrameByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query LocalFrameRevisions($token: String!) {\n    localFrameRevisions(token: $token) {\n      revision\n      createdAt\n      latitude\n      longitude\n      elevationMeters\n      yawDegrees\n    }\n  }\n"): typeof import('./graphql').LocalFrameRevisionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateLocalFrame($request: LocalFrameCreateRequest!) {\n    createLocalFrame(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').CreateLocalFrameDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateLocalFrame($token: String!, $request: LocalFrameUpdateRequest!) {\n    updateLocalFrame(token: $token, request: $request) {\n      token\n      revision\n    }\n  }\n"): typeof import('./graphql').UpdateLocalFrameDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteLocalFrame($token: String!) {\n    deleteLocalFrame(token: $token)\n  }\n"): typeof import('./graphql').DeleteLocalFrameDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query MaintenanceWindows($criteria: MaintenanceWindowSearchCriteria!) {\n    maintenanceWindows(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        timezone\n        slots\n        metadata\n        createdAt\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').MaintenanceWindowsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query MaintenanceWindowByToken($tokens: [String!]!) {\n    maintenanceWindowsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').MaintenanceWindowByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateMaintenanceWindow($request: MaintenanceWindowCreateRequest!) {\n    createMaintenanceWindow(request: $request) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').CreateMaintenanceWindowDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateMaintenanceWindow($token: String!, $request: MaintenanceWindowUpdateRequest!) {\n    updateMaintenanceWindow(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      timezone\n      slots\n      metadata\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').UpdateMaintenanceWindowDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteMaintenanceWindow($token: String!) {\n    deleteMaintenanceWindow(token: $token)\n  }\n"): typeof import('./graphql').DeleteMaintenanceWindowDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query MaintenanceWindowOpening($token: String!, $at: String) {\n    maintenanceWindowOpening(token: $token, at: $at) {\n      found\n      openNow\n      dispatchAfter\n      closes\n    }\n  }\n"): typeof import('./graphql').MaintenanceWindowOpeningDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ProfileDecoder($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      decoder {\n        kind\n        envVersion\n        input\n        document\n        maxReadings\n        estimatedCost\n      }\n      activeProfileVersion {\n        version\n        decoder {\n          kind\n          envVersion\n          input\n          document\n          maxReadings\n          estimatedCost\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').ProfileDecoderDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetDeviceProfileDecoder($profileToken: String!, $document: String!) {\n    setDeviceProfileDecoder(profileToken: $profileToken, document: $document) {\n      token\n      decoder {\n        kind\n        envVersion\n        input\n        document\n        maxReadings\n        estimatedCost\n      }\n    }\n  }\n"): typeof import('./graphql').SetDeviceProfileDecoderDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ClearDeviceProfileDecoder($profileToken: String!) {\n    clearDeviceProfileDecoder(profileToken: $profileToken) {\n      token\n    }\n  }\n"): typeof import('./graphql').ClearDeviceProfileDecoderDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TestPayloadDecoder($input: PayloadDecoderTestInput!) {\n    testPayloadDecoder(input: $input) {\n      ok\n      ignored\n      section\n      readings {\n        key\n        value\n      }\n      skipped {\n        key\n        reason\n      }\n      error {\n        reason\n        path\n        message\n        offset\n      }\n      cost\n      vectors {\n        name\n        ok\n        error\n        cost\n      }\n      uplinks\n    }\n  }\n"): typeof import('./graphql').TestPayloadDecoderDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PayloadDecoderFunctions {\n    payloadDecoderFunctions {\n      name\n      signature\n      description\n    }\n  }\n"): typeof import('./graphql').PayloadDecoderFunctionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PayloadDecoderHealth($profileToken: String!, $minutes: Int) {\n    payloadDecoderHealth(profileToken: $profileToken, minutes: $minutes) {\n      decoded\n      ignored\n      failed\n      suppressed\n    }\n  }\n"): typeof import('./graphql').PayloadDecoderHealthDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PayloadDecoderSamples($profileToken: String!) {\n    payloadDecoderSamples(profileToken: $profileToken) {\n      id\n      profileVersion\n      createdAt\n      deviceToken\n      reason\n      error\n    }\n  }\n"): typeof import('./graphql').PayloadDecoderSamplesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ProvisioningProfiles($criteria: ProvisioningProfileSearchCriteria!) {\n    provisioningProfiles(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').ProvisioningProfilesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ProvisioningProfileByToken($tokens: [String!]!) {\n    provisioningProfilesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      provisionKey\n      strategy\n      credentialType\n      enabled\n      expiresAt\n      maxDevices\n      provisionedDeviceCount\n      secretIssued\n      x509RenewalEnabled\n      x509RenewalGraceSeconds\n      x509RetireOnFirstUse\n      createdAt\n      updatedAt\n      deviceType {\n        id\n        token\n        name\n      }\n      trustAnchor {\n        token\n        name\n      }\n    }\n  }\n"): typeof import('./graphql').ProvisioningProfileByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ProvisioningProfileRenewalKeyChange($tokens: [String!]!) {\n    provisioningProfilesByToken(tokens: $tokens) {\n      x509RenewalKeyChange\n    }\n  }\n"): typeof import('./graphql').ProvisioningProfileRenewalKeyChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetProvisioningProfileRenewal($token: String!, $input: X509RenewalPolicyInput!) {\n    setProvisioningProfileRenewal(token: $token, input: $input) {\n      x509RenewalEnabled\n      x509RenewalGraceSeconds\n      x509RetireOnFirstUse\n    }\n  }\n"): typeof import('./graphql').SetProvisioningProfileRenewalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateProvisioningProfile($request: ProvisioningProfileCreateRequest) {\n    createProvisioningProfile(request: $request) {\n      issuedSecret\n      profile {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').CreateProvisioningProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RotateProvisioningProfileSecret($token: String!) {\n    rotateProvisioningProfileSecret(token: $token) {\n      issuedSecret\n      profile {\n        id\n        token\n        name\n        description\n        provisionKey\n        strategy\n        credentialType\n        enabled\n        expiresAt\n        maxDevices\n        provisionedDeviceCount\n        secretIssued\n        createdAt\n        updatedAt\n        deviceType {\n          id\n          token\n          name\n        }\n        trustAnchor {\n          token\n          name\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').RotateProvisioningProfileSecretDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateProvisioningProfile($token: String!, $request: ProvisioningProfileUpdateRequest!) {\n    updateProvisioningProfile(token: $token, request: $request) {\n      id\n      token\n      name\n      description\n      provisionKey\n      strategy\n      credentialType\n      enabled\n      expiresAt\n      maxDevices\n      provisionedDeviceCount\n      secretIssued\n      createdAt\n      updatedAt\n      deviceType {\n        id\n        token\n        name\n      }\n      trustAnchor {\n        token\n        name\n      }\n    }\n  }\n"): typeof import('./graphql').UpdateProvisioningProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteProvisioningProfile($token: String!) {\n    deleteProvisioningProfile(token: $token)\n  }\n"): typeof import('./graphql').DeleteProvisioningProfileDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RevokeProvisionedDevices($profileToken: String!) {\n    revokeProvisionedDevices(profileToken: $profileToken)\n  }\n"): typeof import('./graphql').RevokeProvisionedDevicesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ResetDeviceProvisioning($deviceToken: String!) {\n    resetDeviceProvisioning(deviceToken: $deviceToken)\n  }\n"): typeof import('./graphql').ResetDeviceProvisioningDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EarmarkedDeviceCount($profile: String!) {\n    devices(criteria: { pageNumber: 1, pageSize: 1, expectedProvisioningProfile: $profile }) {\n      pagination {\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').EarmarkedDeviceCountDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceProvisioning($tokens: [String!]!, $device: String!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      expectedProvisioningProfile {\n        token\n        name\n      }\n    }\n    deviceCredentials(criteria: { pageNumber: 1, pageSize: 100, device: $device }) {\n      results {\n        token\n        enabled\n        provisioningProfile {\n          token\n          name\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceProvisioningDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceEarmarks($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      expectedProvisioningProfile {\n        token\n        name\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceEarmarksDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EntityRelationships($criteria: EntityRelationshipSearchCriteria!) {\n    entityRelationships(criteria: $criteria) {\n      results {\n        id\n        token\n        sourceType\n        source {\n          id\n          token\n        }\n        targetType\n        target {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').EntityRelationshipsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateEntityRelationships($requests: [EntityRelationshipCreateRequest!]!) {\n    createEntityRelationships(requests: $requests) {\n      id\n      token\n    }\n  }\n"): typeof import('./graphql').CreateEntityRelationshipsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveEntityRelationships($tokens: [String!]!) {\n    removeEntityRelationships(tokens: $tokens)\n  }\n"): typeof import('./graphql').RemoveEntityRelationshipsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceReplacements($criteria: DeviceReplacementSearchCriteria!) {\n    deviceReplacements(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n        retiredCredentialTokens\n        newCredentialToken\n        newCredentialType\n        guarantee\n        confirmationReason\n        openUpdates {\n          ticket\n          podUid\n        }\n        device {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceReplacementsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceReplacementsPrevious($criteria: DeviceReplacementSearchCriteria!) {\n    deviceReplacements(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n        retiredCredentialTokens\n        newCredentialToken\n        newCredentialType\n        device {\n          id\n          token\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceReplacementsPreviousDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReplaceDevice($request: DeviceReplaceRequest!) {\n    replaceDevice(request: $request) {\n      device {\n        id\n        token\n      }\n      replacement {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n      }\n      newCredential {\n        id\n        token\n        credentialType\n        credentialId\n      }\n      retiredCredentialTokens\n      sessionsEnded\n    }\n  }\n"): typeof import('./graphql').ReplaceDeviceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReplaceDevicePrevious($request: DeviceReplaceRequest!) {\n    replaceDevice(request: $request) {\n      device {\n        id\n        token\n      }\n      replacement {\n        id\n        occurredTime\n        actor\n        reason\n        unitIdentifier\n      }\n      newCredential {\n        id\n        token\n        credentialType\n        credentialId\n      }\n      retiredCredentialTokens\n    }\n  }\n"): typeof import('./graphql').ReplaceDevicePreviousDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceReplacementOperation($deviceToken: String!) {\n    deviceReplacementOperation(deviceToken: $deviceToken) {\n      operation\n      actor\n      committed\n      reason\n    }\n  }\n"): typeof import('./graphql').DeviceReplacementOperationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ResumeDeviceReplacement($operation: String!, $request: DeviceReplaceRequest!) {\n    resumeDeviceReplacement(operation: $operation, request: $request) {\n      replacement { id newCredentialToken retiredCredentialTokens }\n      newCredential { id token credentialType credentialId }\n    }\n  }\n"): typeof import('./graphql').ResumeDeviceReplacementDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceTrustAnchors($criteria: DeviceTrustAnchorSearchCriteria!) {\n    deviceTrustAnchors(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        certificatePem\n        fingerprintSha256\n        subject\n        issuer\n        notBefore\n        notAfter\n        enabled\n        credentialCount\n        profileCount\n        createdAt\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DeviceTrustAnchorsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceTrustAnchorByToken($tokens: [String!]!) {\n    deviceTrustAnchorsByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      certificatePem\n      fingerprintSha256\n      subject\n      issuer\n      notBefore\n      notAfter\n      enabled\n      credentialCount\n      profileCount\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').DeviceTrustAnchorByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDeviceTrustAnchor($request: DeviceTrustAnchorCreateRequest!) {\n    createDeviceTrustAnchor(request: $request) {\n      id\n      token\n      name\n      fingerprintSha256\n      subject\n      notAfter\n      enabled\n    }\n  }\n"): typeof import('./graphql').CreateDeviceTrustAnchorDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetDeviceTrustAnchorEnabled($token: String!, $request: DeviceTrustAnchorUpdateRequest!) {\n    updateDeviceTrustAnchor(token: $token, request: $request) {\n      id\n      token\n      enabled\n    }\n  }\n"): typeof import('./graphql').SetDeviceTrustAnchorEnabledDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteDeviceTrustAnchor($token: String!) {\n    deleteDeviceTrustAnchor(token: $token)\n  }\n"): typeof import('./graphql').DeleteDeviceTrustAnchorDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ReviewZone($fenceToken: String!, $geometry: String) {\n    reviewZone(fenceToken: $fenceToken, geometry: $geometry) {\n      geometry\n      geometryDigest\n      frameToken\n      frameId\n      frameRevision\n      fenceSetVersion\n    }\n  }\n"): typeof import('./graphql').ReviewZoneDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateZone($request: GeoFenceCreateRequest!, $zoneConfirmation: ZoneConfirmation!) {\n    createGeoFence(request: $request, zoneConfirmation: $zoneConfirmation) {\n      token\n    }\n  }\n"): typeof import('./graphql').CreateZoneDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateZone($token: String!, $request: GeoFenceUpdateRequest!, $zoneConfirmation: ZoneConfirmation!) {\n    updateGeoFence(token: $token, request: $request, zoneConfirmation: $zoneConfirmation) {\n      token\n    }\n  }\n"): typeof import('./graphql').UpdateZoneDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
