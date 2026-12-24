package api

import (
	"slices"
	"testing"
)

const mit = `The MIT License (MIT)

Copyright (c) 2026 Someone

Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
`

func TestReadLicense(t *testing.T) {
	for text, want := range map[string]string{mit: "mit", "All rights reserved.": "other", "": "other", "    Server Side Public License\n    VERSION 1, OCTOBER 16, 2018": "sspl-1.0", "SPDX-License-Identifier: MIT": "other"} {
		if got := readLicense([]byte(text)); got.key != want {
			t.Errorf("%.30q: %s instead of %s", text, got.key, want)
		}
	}
}

func TestLicenseFiles(t *testing.T) {
	names := []string{"COPYING", "license.go", "LICENSE-MIT", "Licence.md", "licenses.json", "LICENCE", "licensing-notes", "UNLICENSE", "LICENSE.old.txt", "README.md"}
	names = slices.DeleteFunc(names, func(n string) bool { return !licenseFile.MatchString(n) || licenseSource.MatchString(n) })
	slices.SortStableFunc(names, func(a, b string) int { return licenseRank(a) - licenseRank(b) })
	if want := []string{"LICENCE", "UNLICENSE", "Licence.md", "LICENSE-MIT", "LICENSE.old.txt", "COPYING"}; !slices.Equal(names, want) {
		t.Errorf("%q instead of %q", names, want)
	}
}
