// Package app contains the product: watchers, the thread, calm rules and channels.
package app

import "github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Elbow", Tagline: "A nudge when it matters, quiet when it does not",
	Description: "Elbow watches web pages, feeds, numbers, dates and your own systems. It writes you one short message when something is worth it, and it can tell you why. It runs on your own server.",
	Repo:        "https://github.com/imranbru99/poke-ai-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "chat", Title: "One thread, short messages", Text: "Everything Elbow has to say arrives in one conversation. Put it on the home screen of your phone, or connect your own Telegram bot."},
		{Icon: "search", Title: "What changed, before and after", Text: "For a web page you see the exact lines that are different. Counters, clocks and other things that change by themselves are ignored."},
		{Icon: "bell", Title: "Calm by default", Text: "Quiet hours, a daily limit and one daily summary. A busy day ends in one list, not in forty messages."},
		{Icon: "check", Title: "Answers that do something", Text: "Press “remind me tonight”, “less of this” or “stop”. The watcher really changes, and Elbow says what it changed."},
		{Icon: "help", Title: "Always a reason", Text: "Each message repeats why you wanted it. A log explains what was sent, what was held back and which rule decided."},
		{Icon: "share", Title: "Recipes for the team", Text: "Share a good watcher as a recipe. Colleagues get a copy of their own, without your keys and private addresses."},
	},
	FAQ: []platform.QA{
		{Q: "What can it watch?", A: "Web pages, RSS and Atom feeds, single values in JSON answers, requests that your own systems send, and dates that come once or repeat."},
		{Q: "Do I need a language model?", A: "No. Comparing, conditions, limits, summaries and reminders are plain rules. A connected model may write the message in friendlier words and rate how useful it is. It cannot send anything, and the facts are always shown next to its words."},
		{Q: "Will it wake me at night?", A: "Not unless you mark a watcher as urgent. During quiet hours messages wait, and in the morning they arrive as one message."},
		{Q: "What happens with a page that changes on every visit?", A: "Elbow looks twice at the start and learns which places change by themselves. A place that changes at four looks in a row is ignored later as well, and the watcher shows you the list so that you can take it back."},
		{Q: "Is it polite to the sites it visits?", A: "Yes. It says honestly that it is a program, follows robots.txt for web pages, asks only whether something is new when the site supports that, never asks the same address more than once in five minutes and waits longer after errors."},
		{Q: "Does it send push messages to my phone?", A: "The web app on your home screen shows messages while it is open. For messages to a locked phone, connect your own Telegram bot or send signed web requests to a service that you use."},
		{Q: "Who can see my watchers and messages?", A: "Only you. Colleagues in the same workspace, the owner included, see shared recipes and word lists, but not your thread. Whoever runs the server can reach the database."},
		{Q: "Is this the Poke app?", A: "No. Elbow is an independent project with its own code and has no connection to the makers of Poke."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Tap", Blurb: "For one person with a few things to keep an eye on.", Limits: map[string]int64{"looks": 8000, "watchers": 10, "seats": 2}, Perks: []string{"10 watchers", "8,000 looks a month", "2 seats", "Telegram and web requests"}},
		{Key: "team", Name: "Nudge", Blurb: "For a team that shares recipes.", Price: 1200, Limits: map[string]int64{"looks": 150000, "watchers": 150, "seats": 15}, Perks: []string{"150 watchers", "150,000 looks a month", "15 seats", "Shared recipes and word lists"}},
		{Key: "org", Name: "Shoulder", Blurb: "For organisations that watch a lot.", Price: 5900, Limits: map[string]int64{"looks": -1, "watchers": -1, "seats": -1}, Perks: []string{"Unlimited watchers", "Unlimited looks", "Unlimited seats", "Everything in Nudge"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/watch", Label: "Watchers", Icon: "search", Min: "viewer"}, {Href: "/app/why", Label: "Why log", Icon: "list", Min: "viewer"}, {Href: "/app/calm", Label: "Calm rules", Icon: "clock", Min: "viewer"}, {Href: "/app/channels", Label: "Channels", Icon: "plug", Min: "viewer"}, {Href: "/app/recipes", Label: "Recipes", Icon: "book", Min: "viewer"}, {Href: "/app/wordlists", Label: "Word lists", Icon: "file", Min: "viewer"},
	},
	Metrics:   map[string]string{"looks": "looks"},
	About:     []string{"Most tools that watch something for you end up shouting. After a week you stop reading, and then you miss the one message that mattered.", "Elbow is built the other way round. Staying quiet is the normal case. It has to have a reason to speak, it tells you that reason, and one press is enough to make it speak less. It runs on a server that you control."},
	DocsIntro: "Create watchers, read the thread and the log, and send events from your own systems.",
}
