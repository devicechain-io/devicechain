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
    "\n  query Buildings($criteria: PaginationInput!) {\n    buildings(criteria: $criteria) {\n      results {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.BuildingsDocument,
    "\n  query BuildingByToken($tokens: [String!]!) {\n    buildingsByToken(tokens: $tokens) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n": typeof types.BuildingByTokenDocument,
    "\n  query PublishedBuilding($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      positionWithheld\n      floors {\n        key\n        name\n        short\n        order\n        z\n        height\n        picture {\n          token\n          widthPx\n          heightPx\n          originX\n          originY\n          metresPerPixel\n          turnDegrees\n        }\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n          devices {\n            token\n            name\n          }\n        }\n      }\n      placements {\n        deviceToken\n        floorKey\n        roomKey\n        point {\n          x\n          y\n          z\n        }\n      }\n      equipment {\n        key\n        label\n        kind\n        floorKey\n        roomKey\n        base {\n          x\n          y\n          z\n        }\n        yawDegrees\n        size {\n          width\n          depth\n          height\n        }\n        binding {\n          device {\n            token\n          }\n          metricKey\n          onAt\n          thresholds {\n            value\n            level\n          }\n          staleAfterSeconds\n          min\n          max\n        }\n      }\n      pipes {\n        key\n        label\n        floorKey\n        diameter\n        from {\n          equipmentKey\n          port\n        }\n        to {\n          equipmentKey\n          port\n        }\n        bends {\n          x\n          y\n          z\n        }\n        binding {\n          device {\n            token\n          }\n          metricKey\n          onAt\n          thresholds {\n            value\n            level\n          }\n          staleAfterSeconds\n          min\n          max\n        }\n      }\n    }\n  }\n": typeof types.PublishedBuildingDocument,
    "\n  query BuildingView($token: String!) {\n    buildingView(token: $token) {\n      name\n      version\n      positionWithheld\n      floors {\n        number\n        rooms {\n          key\n          areaToken\n          outline {\n            x\n            y\n          }\n          devices {\n            token\n            position {\n              x\n              y\n              z\n            }\n          }\n        }\n      }\n    }\n  }\n": typeof types.BuildingViewDocument,
    "\n  query BuildingDraft($token: String!) {\n    buildingDraft(token: $token) {\n      document\n      updatedAt\n      severalFloors\n      equipmentWrites\n    }\n  }\n": typeof types.BuildingDraftDocument,
    "\n  query BuildingVersions($token: String!, $criteria: BuildingVersionCriteria) {\n    buildingVersions(token: $token, criteria: $criteria) {\n      version\n      publishedAt\n      publishedBy\n    }\n  }\n": typeof types.BuildingVersionsDocument,
    "\n  mutation CreateBuilding($request: BuildingCreateRequest!) {\n    createBuilding(request: $request) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n": typeof types.CreateBuildingDocument,
    "\n  mutation SaveBuildingDraft($token: String!, $expectedUpdatedAt: String!, $document: String!) {\n    saveBuildingDraft(token: $token, expectedUpdatedAt: $expectedUpdatedAt, document: $document) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n": typeof types.SaveBuildingDraftDocument,
    "\n  mutation PublishBuilding($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!) {\n    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch) {\n      version\n    }\n  }\n": typeof types.PublishBuildingDocument,
    "\n  mutation RollbackBuilding($token: String!, $version: Int!, $expectedUpdatedAt: String!) {\n    rollbackBuilding(token: $token, version: $version, expectedUpdatedAt: $expectedUpdatedAt) {\n      updatedAt\n    }\n  }\n": typeof types.RollbackBuildingDocument,
    "\n  mutation RefreshBuildingFrame($token: String!, $expectedUpdatedAt: String!) {\n    refreshBuildingFrame(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {\n      updatedAt\n    }\n  }\n": typeof types.RefreshBuildingFrameDocument,
    "\n  mutation DeleteBuilding($token: String!, $expectedUpdatedAt: String!) {\n    deleteBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt)\n  }\n": typeof types.DeleteBuildingDocument,
    "\n  mutation PlaceDevice($request: PlaceDeviceRequest!) {\n    placeDevice(request: $request)\n  }\n": typeof types.PlaceDeviceDocument,
    "\n  mutation UnplaceDevice($request: UnplaceDeviceRequest!) {\n    unplaceDevice(request: $request)\n  }\n": typeof types.UnplaceDeviceDocument,
    "\n  query DevicesToLocate($criteria: DeviceSearchCriteria!) {\n    devices(criteria: $criteria) {\n      results {\n        token\n        name\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": typeof types.DevicesToLocateDocument,
    "\n  query BuildingReportedPositions($token: String!, $deviceTokens: [String!]!) {\n    buildingReportedPositions(token: $token, deviceTokens: $deviceTokens) {\n      token\n      version\n      status\n      room\n      position {\n        x\n        y\n      }\n      accuracy\n      fixTime\n    }\n  }\n": typeof types.BuildingReportedPositionsDocument,
    "\n  query RuleRooms($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        publishedVersion\n      }\n      floors {\n        key\n        name\n        z\n        height\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n        }\n      }\n      roomFences {\n        roomKey\n        roomName\n        fenceToken\n      }\n    }\n  }\n": typeof types.RuleRoomsDocument,
    "\n  query RoomRules($token: String!) {\n    buildingDraft(token: $token) {\n      roomRules\n    }\n  }\n": typeof types.RoomRulesDocument,
    "\n  query PreviewBuildingPublication($token: String!, $expectedUpdatedAt: String!) {\n    previewBuildingPublication(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {\n      roomKey\n      geometry\n      fenceToken\n      geometryDigest\n      frameId\n      frameToken\n      frameRevision\n      fenceSetVersion\n    }\n  }\n": typeof types.PreviewBuildingPublicationDocument,
    "\n  mutation BindRoomFence($request: RoomFenceRequest!) {\n    bindRoomFence(request: $request) {\n      token\n    }\n  }\n": typeof types.BindRoomFenceDocument,
    "\n  mutation RetireRoomFence($request: RoomFenceRequest!) {\n    retireRoomFence(request: $request)\n  }\n": typeof types.RetireRoomFenceDocument,
    "\n  mutation PublishBuildingRooms($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!, $roomConfirmations: [ZoneConfirmation!]) {\n    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch, roomConfirmations: $roomConfirmations) {\n      version\n    }\n  }\n": typeof types.PublishBuildingRoomsDocument,
    "\n  query RoomOwner($tokens: [String!]!) {\n    geoFencesByToken(tokens: $tokens) {\n      token\n      roomOwner {\n        buildingToken\n        buildingName\n        roomKey\n        roomName\n        floorName\n      }\n    }\n  }\n": typeof types.RoomOwnerDocument,
};
const documents: Documents = {
    "\n  query Buildings($criteria: PaginationInput!) {\n    buildings(criteria: $criteria) {\n      results {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BuildingsDocument,
    "\n  query BuildingByToken($tokens: [String!]!) {\n    buildingsByToken(tokens: $tokens) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n": types.BuildingByTokenDocument,
    "\n  query PublishedBuilding($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      positionWithheld\n      floors {\n        key\n        name\n        short\n        order\n        z\n        height\n        picture {\n          token\n          widthPx\n          heightPx\n          originX\n          originY\n          metresPerPixel\n          turnDegrees\n        }\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n          devices {\n            token\n            name\n          }\n        }\n      }\n      placements {\n        deviceToken\n        floorKey\n        roomKey\n        point {\n          x\n          y\n          z\n        }\n      }\n      equipment {\n        key\n        label\n        kind\n        floorKey\n        roomKey\n        base {\n          x\n          y\n          z\n        }\n        yawDegrees\n        size {\n          width\n          depth\n          height\n        }\n        binding {\n          device {\n            token\n          }\n          metricKey\n          onAt\n          thresholds {\n            value\n            level\n          }\n          staleAfterSeconds\n          min\n          max\n        }\n      }\n      pipes {\n        key\n        label\n        floorKey\n        diameter\n        from {\n          equipmentKey\n          port\n        }\n        to {\n          equipmentKey\n          port\n        }\n        bends {\n          x\n          y\n          z\n        }\n        binding {\n          device {\n            token\n          }\n          metricKey\n          onAt\n          thresholds {\n            value\n            level\n          }\n          staleAfterSeconds\n          min\n          max\n        }\n      }\n    }\n  }\n": types.PublishedBuildingDocument,
    "\n  query BuildingView($token: String!) {\n    buildingView(token: $token) {\n      name\n      version\n      positionWithheld\n      floors {\n        number\n        rooms {\n          key\n          areaToken\n          outline {\n            x\n            y\n          }\n          devices {\n            token\n            position {\n              x\n              y\n              z\n            }\n          }\n        }\n      }\n    }\n  }\n": types.BuildingViewDocument,
    "\n  query BuildingDraft($token: String!) {\n    buildingDraft(token: $token) {\n      document\n      updatedAt\n      severalFloors\n      equipmentWrites\n    }\n  }\n": types.BuildingDraftDocument,
    "\n  query BuildingVersions($token: String!, $criteria: BuildingVersionCriteria) {\n    buildingVersions(token: $token, criteria: $criteria) {\n      version\n      publishedAt\n      publishedBy\n    }\n  }\n": types.BuildingVersionsDocument,
    "\n  mutation CreateBuilding($request: BuildingCreateRequest!) {\n    createBuilding(request: $request) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n": types.CreateBuildingDocument,
    "\n  mutation SaveBuildingDraft($token: String!, $expectedUpdatedAt: String!, $document: String!) {\n    saveBuildingDraft(token: $token, expectedUpdatedAt: $expectedUpdatedAt, document: $document) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n": types.SaveBuildingDraftDocument,
    "\n  mutation PublishBuilding($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!) {\n    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch) {\n      version\n    }\n  }\n": types.PublishBuildingDocument,
    "\n  mutation RollbackBuilding($token: String!, $version: Int!, $expectedUpdatedAt: String!) {\n    rollbackBuilding(token: $token, version: $version, expectedUpdatedAt: $expectedUpdatedAt) {\n      updatedAt\n    }\n  }\n": types.RollbackBuildingDocument,
    "\n  mutation RefreshBuildingFrame($token: String!, $expectedUpdatedAt: String!) {\n    refreshBuildingFrame(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {\n      updatedAt\n    }\n  }\n": types.RefreshBuildingFrameDocument,
    "\n  mutation DeleteBuilding($token: String!, $expectedUpdatedAt: String!) {\n    deleteBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt)\n  }\n": types.DeleteBuildingDocument,
    "\n  mutation PlaceDevice($request: PlaceDeviceRequest!) {\n    placeDevice(request: $request)\n  }\n": types.PlaceDeviceDocument,
    "\n  mutation UnplaceDevice($request: UnplaceDeviceRequest!) {\n    unplaceDevice(request: $request)\n  }\n": types.UnplaceDeviceDocument,
    "\n  query DevicesToLocate($criteria: DeviceSearchCriteria!) {\n    devices(criteria: $criteria) {\n      results {\n        token\n        name\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": types.DevicesToLocateDocument,
    "\n  query BuildingReportedPositions($token: String!, $deviceTokens: [String!]!) {\n    buildingReportedPositions(token: $token, deviceTokens: $deviceTokens) {\n      token\n      version\n      status\n      room\n      position {\n        x\n        y\n      }\n      accuracy\n      fixTime\n    }\n  }\n": types.BuildingReportedPositionsDocument,
    "\n  query RuleRooms($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        publishedVersion\n      }\n      floors {\n        key\n        name\n        z\n        height\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n        }\n      }\n      roomFences {\n        roomKey\n        roomName\n        fenceToken\n      }\n    }\n  }\n": types.RuleRoomsDocument,
    "\n  query RoomRules($token: String!) {\n    buildingDraft(token: $token) {\n      roomRules\n    }\n  }\n": types.RoomRulesDocument,
    "\n  query PreviewBuildingPublication($token: String!, $expectedUpdatedAt: String!) {\n    previewBuildingPublication(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {\n      roomKey\n      geometry\n      fenceToken\n      geometryDigest\n      frameId\n      frameToken\n      frameRevision\n      fenceSetVersion\n    }\n  }\n": types.PreviewBuildingPublicationDocument,
    "\n  mutation BindRoomFence($request: RoomFenceRequest!) {\n    bindRoomFence(request: $request) {\n      token\n    }\n  }\n": types.BindRoomFenceDocument,
    "\n  mutation RetireRoomFence($request: RoomFenceRequest!) {\n    retireRoomFence(request: $request)\n  }\n": types.RetireRoomFenceDocument,
    "\n  mutation PublishBuildingRooms($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!, $roomConfirmations: [ZoneConfirmation!]) {\n    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch, roomConfirmations: $roomConfirmations) {\n      version\n    }\n  }\n": types.PublishBuildingRoomsDocument,
    "\n  query RoomOwner($tokens: [String!]!) {\n    geoFencesByToken(tokens: $tokens) {\n      token\n      roomOwner {\n        buildingToken\n        buildingName\n        roomKey\n        roomName\n        floorName\n      }\n    }\n  }\n": types.RoomOwnerDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Buildings($criteria: PaginationInput!) {\n    buildings(criteria: $criteria) {\n      results {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').BuildingsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BuildingByToken($tokens: [String!]!) {\n    buildingsByToken(tokens: $tokens) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n"): typeof import('./graphql').BuildingByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PublishedBuilding($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      positionWithheld\n      floors {\n        key\n        name\n        short\n        order\n        z\n        height\n        picture {\n          token\n          widthPx\n          heightPx\n          originX\n          originY\n          metresPerPixel\n          turnDegrees\n        }\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n          devices {\n            token\n            name\n          }\n        }\n      }\n      placements {\n        deviceToken\n        floorKey\n        roomKey\n        point {\n          x\n          y\n          z\n        }\n      }\n      equipment {\n        key\n        label\n        kind\n        floorKey\n        roomKey\n        base {\n          x\n          y\n          z\n        }\n        yawDegrees\n        size {\n          width\n          depth\n          height\n        }\n        binding {\n          device {\n            token\n          }\n          metricKey\n          onAt\n          thresholds {\n            value\n            level\n          }\n          staleAfterSeconds\n          min\n          max\n        }\n      }\n      pipes {\n        key\n        label\n        floorKey\n        diameter\n        from {\n          equipmentKey\n          port\n        }\n        to {\n          equipmentKey\n          port\n        }\n        bends {\n          x\n          y\n          z\n        }\n        binding {\n          device {\n            token\n          }\n          metricKey\n          onAt\n          thresholds {\n            value\n            level\n          }\n          staleAfterSeconds\n          min\n          max\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').PublishedBuildingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BuildingView($token: String!) {\n    buildingView(token: $token) {\n      name\n      version\n      positionWithheld\n      floors {\n        number\n        rooms {\n          key\n          areaToken\n          outline {\n            x\n            y\n          }\n          devices {\n            token\n            position {\n              x\n              y\n              z\n            }\n          }\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').BuildingViewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BuildingDraft($token: String!) {\n    buildingDraft(token: $token) {\n      document\n      updatedAt\n      severalFloors\n      equipmentWrites\n    }\n  }\n"): typeof import('./graphql').BuildingDraftDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BuildingVersions($token: String!, $criteria: BuildingVersionCriteria) {\n    buildingVersions(token: $token, criteria: $criteria) {\n      version\n      publishedAt\n      publishedBy\n    }\n  }\n"): typeof import('./graphql').BuildingVersionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateBuilding($request: BuildingCreateRequest!) {\n    createBuilding(request: $request) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n"): typeof import('./graphql').CreateBuildingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SaveBuildingDraft($token: String!, $expectedUpdatedAt: String!, $document: String!) {\n    saveBuildingDraft(token: $token, expectedUpdatedAt: $expectedUpdatedAt, document: $document) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n"): typeof import('./graphql').SaveBuildingDraftDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PublishBuilding($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!) {\n    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch) {\n      version\n    }\n  }\n"): typeof import('./graphql').PublishBuildingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RollbackBuilding($token: String!, $version: Int!, $expectedUpdatedAt: String!) {\n    rollbackBuilding(token: $token, version: $version, expectedUpdatedAt: $expectedUpdatedAt) {\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').RollbackBuildingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RefreshBuildingFrame($token: String!, $expectedUpdatedAt: String!) {\n    refreshBuildingFrame(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').RefreshBuildingFrameDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteBuilding($token: String!, $expectedUpdatedAt: String!) {\n    deleteBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt)\n  }\n"): typeof import('./graphql').DeleteBuildingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PlaceDevice($request: PlaceDeviceRequest!) {\n    placeDevice(request: $request)\n  }\n"): typeof import('./graphql').PlaceDeviceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UnplaceDevice($request: UnplaceDeviceRequest!) {\n    unplaceDevice(request: $request)\n  }\n"): typeof import('./graphql').UnplaceDeviceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DevicesToLocate($criteria: DeviceSearchCriteria!) {\n    devices(criteria: $criteria) {\n      results {\n        token\n        name\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DevicesToLocateDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BuildingReportedPositions($token: String!, $deviceTokens: [String!]!) {\n    buildingReportedPositions(token: $token, deviceTokens: $deviceTokens) {\n      token\n      version\n      status\n      room\n      position {\n        x\n        y\n      }\n      accuracy\n      fixTime\n    }\n  }\n"): typeof import('./graphql').BuildingReportedPositionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query RuleRooms($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        publishedVersion\n      }\n      floors {\n        key\n        name\n        z\n        height\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n        }\n      }\n      roomFences {\n        roomKey\n        roomName\n        fenceToken\n      }\n    }\n  }\n"): typeof import('./graphql').RuleRoomsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query RoomRules($token: String!) {\n    buildingDraft(token: $token) {\n      roomRules\n    }\n  }\n"): typeof import('./graphql').RoomRulesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PreviewBuildingPublication($token: String!, $expectedUpdatedAt: String!) {\n    previewBuildingPublication(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {\n      roomKey\n      geometry\n      fenceToken\n      geometryDigest\n      frameId\n      frameToken\n      frameRevision\n      fenceSetVersion\n    }\n  }\n"): typeof import('./graphql').PreviewBuildingPublicationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation BindRoomFence($request: RoomFenceRequest!) {\n    bindRoomFence(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').BindRoomFenceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RetireRoomFence($request: RoomFenceRequest!) {\n    retireRoomFence(request: $request)\n  }\n"): typeof import('./graphql').RetireRoomFenceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PublishBuildingRooms($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!, $roomConfirmations: [ZoneConfirmation!]) {\n    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch, roomConfirmations: $roomConfirmations) {\n      version\n    }\n  }\n"): typeof import('./graphql').PublishBuildingRoomsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query RoomOwner($tokens: [String!]!) {\n    geoFencesByToken(tokens: $tokens) {\n      token\n      roomOwner {\n        buildingToken\n        buildingName\n        roomKey\n        roomName\n        floorName\n      }\n    }\n  }\n"): typeof import('./graphql').RoomOwnerDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
