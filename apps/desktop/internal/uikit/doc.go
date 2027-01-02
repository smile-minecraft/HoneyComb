// Package uikit provides the reusable MyGo UI building blocks, motion
// springs, surface shadows, and accessible control primitives shared across
// HoneyComb Studio panels.
//
// uikit sits above apps/desktop/internal/studioparts (reusing its low-level
// color/contrast helpers) and never imports studio. Panels pass a lightweight
// Theme binding so every component follows live theme switches and typography
// settings without coupling to *studio.Model.
package uikit
