package httpapi

import (
	"net/http"

	"github.com/mochyai/mochy/internal/kernel"
	usage "github.com/mochyai/mochy/internal/usage/domain"
)

func (s Services) credit(r *http.Request, _ caller) (int, any, error) {
	var body struct {
		ID     usage.CreditID `json:"credit_id"`
		Owner  kernel.OwnerID `json:"owner"`
		Amount int64          `json:"amount_micro"`
		Reason string         `json:"reason"`
	}
	if err := decode(r, &body); err != nil {
		return 0, nil, err
	}
	result, err := s.Credit.Apply(r.Context(), usage.CreditSpec{
		ID: body.ID, Owner: body.Owner, ChannelID: r.PathValue("id"), Amount: body.Amount, Reason: body.Reason,
	})
	return http.StatusOK, result, err
}
