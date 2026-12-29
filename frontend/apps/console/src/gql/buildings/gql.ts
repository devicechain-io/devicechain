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
    "\n  query PublishedBuilding($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      positionWithheld\n      floor {\n        key\n        name\n        picture {\n          token\n          widthPx\n          heightPx\n          originX\n          originY\n          metresPerPixel\n          turnDegrees\n        }\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n          devices {\n            token\n            name\n          }\n        }\n      }\n      placements {\n        deviceToken\n        roomKey\n        point {\n          x\n          y\n          z\n        }\n      }\n    }\n  }\n": typeof types.PublishedBuildingDocument,
    "\n  query BuildingDraft($token: String!) {\n    buildingDraft(token: $token)\n  }\n": typeof types.BuildingDraftDocument,
};
const documents: Documents = {
    "\n  query Buildings($criteria: PaginationInput!) {\n    buildings(criteria: $criteria) {\n      results {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BuildingsDocument,
    "\n  query BuildingByToken($tokens: [String!]!) {\n    buildingsByToken(tokens: $tokens) {\n      token\n      name\n      updatedAt\n      publishedVersion\n      placementEpoch\n    }\n  }\n": types.BuildingByTokenDocument,
    "\n  query PublishedBuilding($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      positionWithheld\n      floor {\n        key\n        name\n        picture {\n          token\n          widthPx\n          heightPx\n          originX\n          originY\n          metresPerPixel\n          turnDegrees\n        }\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n          devices {\n            token\n            name\n          }\n        }\n      }\n      placements {\n        deviceToken\n        roomKey\n        point {\n          x\n          y\n          z\n        }\n      }\n    }\n  }\n": types.PublishedBuildingDocument,
    "\n  query BuildingDraft($token: String!) {\n    buildingDraft(token: $token)\n  }\n": types.BuildingDraftDocument,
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
export function graphql(source: "\n  query PublishedBuilding($token: String!) {\n    publishedBuilding(token: $token) {\n      building {\n        token\n        name\n        updatedAt\n        publishedVersion\n        placementEpoch\n      }\n      positionWithheld\n      floor {\n        key\n        name\n        picture {\n          token\n          widthPx\n          heightPx\n          originX\n          originY\n          metresPerPixel\n          turnDegrees\n        }\n        rooms {\n          key\n          name\n          polygon {\n            x\n            y\n          }\n          devices {\n            token\n            name\n          }\n        }\n      }\n      placements {\n        deviceToken\n        roomKey\n        point {\n          x\n          y\n          z\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').PublishedBuildingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BuildingDraft($token: String!) {\n    buildingDraft(token: $token)\n  }\n"): typeof import('./graphql').BuildingDraftDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
