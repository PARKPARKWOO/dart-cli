// Package domains wires all domain registrations.
package domains

import (
	"github.com/PARKPARKWOO/dart-cli/domains/corp"
	"github.com/PARKPARKWOO/dart-cli/domains/doc"
	"github.com/PARKPARKWOO/dart-cli/domains/filing"
	"github.com/PARKPARKWOO/dart-cli/domains/fs"
	"github.com/PARKPARKWOO/dart-cli/domains/holder"
	"github.com/PARKPARKWOO/dart-cli/domains/report"
)

func RegisterAll() {
	corp.Register()
	doc.Register()
	fs.Register()
	filing.Register()
	holder.Register()
	report.Register()
}
