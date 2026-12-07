from __future__ import annotations

import pytest

from sdk import stop_loss_pnl_ratio


def test_long_r_multiple() -> None:
    assert stop_loss_pnl_ratio(100.0, 95.0, 250.0) == 50.0


def test_short_r_multiple() -> None:
    assert stop_loss_pnl_ratio(100.0, 105.0, 150.0) == 30.0


def test_qty_scales_risk() -> None:
    assert stop_loss_pnl_ratio(100.0, 95.0, 1000.0, qty=10) == 20.0


def test_loss_is_negative() -> None:
    assert stop_loss_pnl_ratio(100.0, 95.0, -25.0) == -5.0


def test_zero_stop_distance_raises() -> None:
    with pytest.raises(ValueError):
        stop_loss_pnl_ratio(100.0, 100.0, 10.0)


def test_non_positive_qty_raises() -> None:
    with pytest.raises(ValueError):
        stop_loss_pnl_ratio(100.0, 95.0, 10.0, qty=0)


def test_non_finite_input_raises() -> None:
    with pytest.raises(ValueError):
        stop_loss_pnl_ratio(float("nan"), 95.0, 10.0)
