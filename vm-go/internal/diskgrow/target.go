package diskgrow

import (
	"errors"
	"fmt"
)

const (
	GiB         = 1 << 30
	MinIncrease = 8
	MaxGiB      = 1024
)

func MinimumTarget(current int64) int {
	return int((current+GiB-1)/GiB) + MinIncrease
}

func ValidateTarget(current int64, target int) error {
	if current <= 0 {
		return errors.New("硬盘镜像为空")
	}
	if target > MaxGiB || target < MinimumTarget(current) {
		return fmt.Errorf("硬盘只能调大，每次至少增加 %d GB，上限 %d GB", MinIncrease, MaxGiB)
	}
	return nil
}

func NeedsGrowth(current int64, target int) (bool, error) {
	if target == 0 || (target > 0 && target <= MaxGiB && int64(target)*GiB <= current) {
		return false, nil
	}
	err := ValidateTarget(current, target)
	return err == nil, err
}
