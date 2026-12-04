"""F&O instrument master, expiry resolution and margin model (SS-054).

This is the data foundation only: it parses Upstox-style instrument records,
resolves futures/options by underlying, expiry, strike and type, rounds orders
to lot/tick size, and computes an indicative intraday margin. It never calls a
vendor or places an order. Expired-contract history is plan-gated; see
``docs/compliance/sebi-algo-compliance.md`` and the issue notes.
"""

from __future__ import annotations

from dataclasses import dataclass
from datetime import date, datetime, timezone
from decimal import ROUND_FLOOR, ROUND_HALF_UP, Decimal
from typing import Any, Iterable, Literal, Mapping

from costs import Segment, money

OptionType = Literal["CE", "PE"]
InstrumentKind = Literal["FUT", "CE", "PE"]


class DerivativeError(ValueError):
    """Raised for malformed contracts or unresolved instruments."""


class InsufficientMargin(DerivativeError):
    """Raised when required margin exceeds available capital."""


def _to_date(value: Any) -> date:
    if isinstance(value, date) and not isinstance(value, datetime):
        return value
    if isinstance(value, datetime):
        return value.date()
    if isinstance(value, (int, float)):
        # Upstox expiry is often epoch milliseconds.
        timestamp = float(value)
        if timestamp > 10_000_000_000:
            timestamp /= 1000.0
        return datetime.fromtimestamp(timestamp, tz=timezone.utc).date()
    text = str(value).strip()
    if not text:
        raise DerivativeError("expiry is required")
    for layout in ("%Y-%m-%d", "%d-%m-%Y", "%Y/%m/%d"):
        try:
            return datetime.strptime(text, layout).date()
        except ValueError:
            continue
    raise DerivativeError(f"unsupported expiry format: {value!r}")


def _to_decimal(value: Any, name: str) -> Decimal:
    try:
        result = Decimal(str(value))
    except Exception as exc:  # noqa: BLE001 - convert to a domain error
        raise DerivativeError(f"invalid {name}: {value!r}") from exc
    if not result.is_finite() or result < 0:
        raise DerivativeError(f"{name} must be a non-negative number")
    return result


@dataclass(frozen=True, slots=True)
class DerivativeContract:
    """One futures or options contract."""

    instrument_key: str
    underlying: str
    expiry: date
    kind: InstrumentKind
    lot_size: int
    tick_size: Decimal
    strike: Decimal | None = None
    option_type: OptionType | None = None

    def __post_init__(self) -> None:
        if not self.instrument_key.strip() or not self.underlying.strip():
            raise DerivativeError("instrument_key and underlying are required")
        if self.kind not in ("FUT", "CE", "PE"):
            raise DerivativeError(f"unsupported instrument kind {self.kind!r}")
        if self.kind in ("CE", "PE"):
            if self.strike is None or self.option_type is None:
                raise DerivativeError("options require strike and option_type")
            if self.option_type != self.kind:
                raise DerivativeError("option_type must match kind CE/PE")
        else:
            if self.strike is not None or self.option_type is not None:
                raise DerivativeError("futures must not carry strike/option_type")
        if self.lot_size < 1 or self.tick_size <= 0:
            raise DerivativeError("lot_size must be >= 1 and tick_size > 0")

    @property
    def segment(self) -> Segment:
        return (
            Segment.FNO_OPTIONS_INTRADAY
            if self.kind in ("CE", "PE")
            else Segment.FNO_FUTURES_INTRADAY
        )

    @property
    def is_option(self) -> bool:
        return self.kind in ("CE", "PE")

    def to_dict(self) -> dict[str, Any]:
        return {
            "instrument_key": self.instrument_key,
            "underlying": self.underlying,
            "expiry": self.expiry.isoformat(),
            "kind": self.kind,
            "strike": None if self.strike is None else str(self.strike),
            "option_type": self.option_type,
            "lot_size": self.lot_size,
            "tick_size": str(self.tick_size),
            "segment": self.segment.value,
        }


def parse_instruments(
    records: Iterable[Mapping[str, Any]],
) -> list[DerivativeContract]:
    """Parse Upstox-style instrument JSON records into contracts.

    Accepted fields: ``instrument_key``/``instrument_token``, ``underlying_symbol``
    or ``asset_symbol``, ``expiry``, ``instrument_type`` (FUT/CE/PE),
    ``strike_price``, ``lot_size``, ``tick_size``. Non-derivative rows are
    ignored.
    """
    contracts: list[DerivativeContract] = []
    for record in records:
        raw_kind = str(record.get("instrument_type", "")).upper()
        if raw_kind not in ("FUT", "CE", "PE"):
            continue
        underlying = str(
            record.get("underlying_symbol")
            or record.get("asset_symbol")
            or record.get("underlying")
            or ""
        ).upper()
        key = str(
            record.get("instrument_key")
            or record.get("instrument_token")
            or ""
        )
        if not underlying or not key:
            continue
        strike = (
            _to_decimal(record["strike_price"], "strike_price")
            if raw_kind in ("CE", "PE")
            else None
        )
        contracts.append(
            DerivativeContract(
                instrument_key=key,
                underlying=underlying,
                expiry=_to_date(record.get("expiry")),
                kind=raw_kind,  # type: ignore[arg-type]
                lot_size=int(record.get("lot_size", 1)),
                tick_size=_to_decimal(record.get("tick_size", "0.05"), "tick_size"),
                strike=strike,
                option_type=raw_kind if raw_kind in ("CE", "PE") else None,  # type: ignore[arg-type]
            )
        )
    return contracts


@dataclass(frozen=True, slots=True)
class ContractMaster:
    """Resolvable set of derivative contracts with an expiry calendar."""

    contracts: tuple[DerivativeContract, ...]

    @classmethod
    def from_records(
        cls, records: Iterable[Mapping[str, Any]]
    ) -> ContractMaster:
        return cls(tuple(parse_instruments(records)))

    def expiries(self, underlying: str) -> tuple[date, ...]:
        symbol = underlying.strip().upper()
        return tuple(
            sorted(
                {
                    contract.expiry
                    for contract in self.contracts
                    if contract.underlying == symbol
                }
            )
        )

    def futures(
        self, underlying: str, expiry: date | None = None
    ) -> list[DerivativeContract]:
        symbol = underlying.strip().upper()
        return [
            contract
            for contract in self.contracts
            if contract.underlying == symbol
            and contract.kind == "FUT"
            and (expiry is None or contract.expiry == expiry)
        ]

    def options(
        self,
        underlying: str,
        expiry: date,
        strike: Decimal,
        option_type: OptionType,
    ) -> list[DerivativeContract]:
        symbol = underlying.strip().upper()
        return [
            contract
            for contract in self.contracts
            if contract.underlying == symbol
            and contract.expiry == expiry
            and contract.strike == strike
            and contract.option_type == option_type
        ]

    def resolve(
        self,
        underlying: str,
        *,
        expiry: date | None = None,
        strike: Decimal | None = None,
        option_type: OptionType | None = None,
    ) -> DerivativeContract:
        """Resolve the nearest matching contract or raise ``DerivativeError``."""
        symbol = underlying.strip().upper()
        if expiry is None:
            candidates = [
                contract for contract in self.contracts if contract.underlying == symbol
            ]
            if not candidates:
                raise DerivativeError(f"no contracts for {symbol}")
            expiry = min(contract.expiry for contract in candidates)
        if strike is None and option_type is None:
            matches = self.futures(symbol, expiry)
        else:
            if strike is None or option_type is None:
                raise DerivativeError("options resolution needs strike and option_type")
            matches = self.options(symbol, expiry, strike, option_type)
        if not matches:
            raise DerivativeError(
                f"no contract for {symbol} expiry={expiry} "
                f"strike={strike} type={option_type}"
            )
        return sorted(matches, key=lambda contract: contract.instrument_key)[0]


@dataclass(frozen=True, slots=True)
class MarginModel:
    """Indicative intraday F&O margin model (not exchange SPAN)."""

    futures_margin_pct: Decimal = Decimal("0.12")
    options_margin_pct: Decimal = Decimal("0.10")
    minimum_margin: Decimal = Decimal("0.00")

    def __post_init__(self) -> None:
        for name, value in (
            ("futures_margin_pct", self.futures_margin_pct),
            ("options_margin_pct", self.options_margin_pct),
        ):
            if not (Decimal("0") < value <= Decimal("1")):
                raise DerivativeError(f"{name} must be in (0, 1]")
        if self.minimum_margin < 0:
            raise DerivativeError("minimum_margin must be non-negative")

    def required_margin(
        self,
        contract: DerivativeContract,
        *,
        quantity: int,
        price: Decimal,
        underlying_price: Decimal | None = None,
    ) -> Decimal:
        """Return the margin for ``quantity`` lots at ``price``.

        Futures: notional × futures %. Options: premium notional plus a
        percentage of the underlying notional (or strike when no underlying
        price is supplied).
        """
        if quantity < 1:
            raise DerivativeError("quantity must be >= 1")
        if price <= 0:
            raise DerivativeError("price must be positive")
        lots = Decimal(quantity) * Decimal(contract.lot_size)
        notional = money(price * lots)
        if not contract.is_option:
            margin = money(notional * self.futures_margin_pct)
        else:
            premium_margin = notional
            reference = (
                underlying_price
                if underlying_price is not None
                else contract.strike
            )
            if reference is None or reference <= 0:
                reference = price
            underlying_notional = money(reference * lots)
            risk_margin = money(underlying_notional * self.options_margin_pct)
            margin = max(premium_margin, risk_margin)
        return max(margin, self.minimum_margin)

    def enforce(
        self,
        contract: DerivativeContract,
        *,
        quantity: int,
        price: Decimal,
        available_capital: Decimal,
        underlying_price: Decimal | None = None,
    ) -> Decimal:
        required = self.required_margin(
            contract,
            quantity=quantity,
            price=price,
            underlying_price=underlying_price,
        )
        if required > available_capital:
            raise InsufficientMargin(
                f"required margin {required} exceeds available {available_capital}"
            )
        return required

    def leverage(self, contract: DerivativeContract) -> Decimal:
        rate = (
            self.options_margin_pct
            if contract.is_option
            else self.futures_margin_pct
        )
        return Decimal("1") / rate


def round_to_lot(quantity: int, lot_size: int) -> int:
    """Floor a quantity to a whole number of lots."""
    if lot_size < 1:
        raise DerivativeError("lot_size must be >= 1")
    if quantity <= 0:
        return 0
    return (quantity // lot_size) * lot_size


def round_to_tick(price: Decimal, tick_size: Decimal) -> Decimal:
    """Round a price to the nearest exchange tick (half-up)."""
    if tick_size <= 0:
        raise DerivativeError("tick_size must be positive")
    steps = (price / tick_size).to_integral_value(rounding=ROUND_HALF_UP)
    return (steps * tick_size).quantize(Decimal("0.0001"))


def affordable_lots(
    contract: DerivativeContract,
    *,
    price: Decimal,
    available_capital: Decimal,
    margin_model: MarginModel,
    underlying_price: Decimal | None = None,
) -> int:
    """Largest whole-lot quantity whose margin fits the available capital."""
    lots = 0
    while True:
        candidate = lots + 1
        required = margin_model.required_margin(
            contract,
            quantity=candidate,
            price=price,
            underlying_price=underlying_price,
        )
        if required > available_capital:
            return lots * contract.lot_size
        lots = candidate
        if lots > 100_000:  # defensive bound for absurd inputs
            return lots * contract.lot_size


def floor_quantity(quantity: Decimal, lot_size: int) -> int:
    """Floor a Decimal quantity to lot size (used by execution integrations)."""
    return round_to_lot(
        int(quantity.to_integral_value(rounding=ROUND_FLOOR)), lot_size
    )
