package wire

import (
	"log/slog"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	titlesapp "github.com/mochyai/mochy/internal/titles/app"
	titlesdomain "github.com/mochyai/mochy/internal/titles/domain"
)

func (s *stack) buildTitles(cfg titlesdomain.Config) {
	s.Titles = titlesapp.New(cfg, titlesapp.Deps{
		Work:          s.Queue,
		Conv:          s.Conv,
		SetTitle:      convapp.NewSetTitle(s.convTx),
		Lines:         actapp.NewLineTitles(s.DB, s.Activity.Bind, s.Activity.BindRead),
		Models:        s.Model.Models,
		ModelSettings: s.Model.Settings,
		Router:        s.Model.Router,
		Runs:          s.Runs,
		Log:           slog.Default(),
	})
}
