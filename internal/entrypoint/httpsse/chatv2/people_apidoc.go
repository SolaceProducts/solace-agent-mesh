// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (ChatPerson) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ChatPerson is one person in the directory.`,
		Fields: map[string]apidoc.Field{
			"ID":            {Doc: `ID identifies the person in the directory. Use it as the user id when you share something with this person.`},
			"Type":          {Doc: `Type is always "person".`},
			"DisplayName":   {Doc: `DisplayName is the full name to show people.`},
			"PreferredName": {Doc: `PreferredName is the name the person goes by.`},
			"WorkEmail":     {Doc: `WorkEmail is the person's work email address.`},
			"JobTitle":      {Doc: `JobTitle is the person's role.`},
			"Department":    {Doc: `Department is the team or department the person belongs to.`},
			"Location":      {Doc: `Location is where the person works.`},
		},
	}
}

func (ListPeopleRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListPeopleRequest searches the directory.`,
		Fields: map[string]apidoc.Field{
			"Page":   {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters. A page holds at most 25 people.`},
			"Search": {Doc: `Search is the text to match against names and email addresses. It is required, 1 to 50 characters.`},
		},
	}
}
