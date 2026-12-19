package main

import "time"

// timeFixture is the fixed clock the CLI tests run on.
var timeFixture = time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)

// installedThemeID is the theme the fake daemon reports as active.
const installedThemeID = "honeycomb-dark"
