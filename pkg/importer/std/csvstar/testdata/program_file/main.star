load("accounts.star", "ACCOUNTS")

date = parse_date(column("Date"), "2006-01-02")
amt = parse_amount(column("Amount"))
account = map_value(column("Category"), ACCOUNTS)

emit_transaction(
    date = date,
    amount = amt,
    currency = "USD",
    account = account,
    narration = column("Description"),
)
