package production

import (
	"context"
	"errors"
	"testing"

	admindomain "example.com/loja-3d/backend/internal/domain/admin"
	productiondomain "example.com/loja-3d/backend/internal/domain/production"
)

func TestCreateQualityInspectionCannotApproveOrReject(t *testing.T) {
	service := &Service{}
	operator := admindomain.Session{Role: "production_operator", UserID: "operator"}
	for _, result := range []productiondomain.InspectionResult{productiondomain.InspectionApproved, productiondomain.InspectionRejected} {
		t.Run(string(result), func(t *testing.T) {
			if _, err := service.CreateQualityInspection(context.Background(), operator, "run", InspectionInput{Result: result}); !errors.Is(err, ErrForbidden) {
				t.Fatalf("result %q must be rejected before repository access: %v", result, err)
			}
		})
	}
}
