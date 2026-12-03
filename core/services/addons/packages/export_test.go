// SPDX-License-Identifier: MIT
package packages

// The signed bundle specs live in the external test package, because they
// compare receipts with core/services/addons/recovery, which imports this one.
var (
	TestArchive  = archive
	TestFixture  = fixture
	TestLocalOCI = localOCI
)
