package provider

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var numericIDPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

// numericIDValidators checks that a reference is a HostStack numeric id —
// the `id` attribute of another hoststack_* resource.
func numericIDValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(numericIDPattern,
			"must be a numeric HostStack id, such as the `id` attribute of another hoststack_* resource"),
	}
}
