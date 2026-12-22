// Power Query (M) optional CSV variant for Power BI Desktop & Excel
// Consumes GET /v1/transactions.csv using the same BaseUrl convention.

let
    BaseUrl = "http://localhost:8080",

    RawCsv = Web.Contents(
        BaseUrl,
        [
            RelativePath = "v1/transactions.csv",
            Headers = [Accept = "text/csv"]
        ]
    ),
    ParsedCsv = Csv.Document(
        RawCsv,
        [
            Delimiter = ",",
            Columns = 11,
            Encoding = 65001,
            QuoteStyle = QuoteStyle.Csv
        ]
    ),
    PromotedHeaders = Table.PromoteHeaders(ParsedCsv, [PromoteAllScalars = true]),
    Typed = Table.TransformColumnTypes(
        PromotedHeaders,
        {
            {"id", type text},
            {"date", type date},
            {"occurred_at", type datetimezone},
            {"type", type text},
            {"category", type text},
            {"account", type text},
            {"counterparty", type text},
            {"description", type text},
            {"currency", type text},
            {"amount", Int64.Type},
            {"reverses_id", type text}
        },
        "en-GB"
    )
in
    Typed
