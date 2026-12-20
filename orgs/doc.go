// Package orgs adds organizations to a GoDjangGo project: every user belongs
// to a personal organization, may create and join others, and works inside
// /o/{slug}/ with one of three fixed roles (owner, admin, member).
//
// The package is the data model and store (App, Organization, Membership,
// Invitation, Store), the authorization rules (roles, permissions, the pure
// rule helpers), the request machinery (the /o/{slug} middleware, Current,
// HasPermission, RequirePermission, Where, RouteProvider) and the built-in
// pages (Handlers). docs/organizations.md is the user-facing description.
package orgs
