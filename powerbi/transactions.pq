// Power Query (M) script for Power BI Desktop & Excel
// Primary BI path: flat JSON endpoint GET /v1/transactions
//
// Setup:
//   1. Create a Text parameter named `BaseUrl` in Power Query (Manage Parameters),
//      e.g. "http://localhost:8080" (Windows native or WSL2 with localhostForwarding)
//      or "http://<wsl-or-ubuntu-ip>:8080".
//   2. Optional Text parameters: `FromDate` (e.g. "2026-01-01") and `ToDate` (e.g. "2026-12-31").

let
    // Change this or replace with a Power Query Parameter named BaseUrl
    BaseUrl = "http://localhost:8080",
    FromDate = "",
    ToDate = "",

    QueryParams = Record.RemoveFields(
        [
            from = if FromDate <> "" then FromDate else null,
            to   = if ToDate <> "" then ToDate else null
        ],
        List.Select({"from", "to"}, each Record.Field([from = FromDate, to = ToDate], _) = "")
    ),

    // RelativePath keeps the data source root stable for Power BI refresh ability
    RawResponse = Web.Contents(
        BaseUrl,
        [
            RelativePath = "v1/transactions",
            Query = QueryParams,
            Headers = [Accept = "application/json"]
        ]
    ),
    JsonList = Json.Document(RawResponse),

    ExpectedColumns = {
        "id",
        "date",
        "occurred_at",
        "type",
        "category",
        "account",
        "counterparty",
        "description",
        "currency",
        "amount",
        "reverses_id"
    },

    AsTable =
        if List.IsEmpty(JsonList) then
            #table(ExpectedColumns, {})
        else
            Table.FromRecords(JsonList, ExpectedColumns, MissingField.UseNull),

    // Explicit schema typing: signed whole-number GBP integers (positive revenue, negative expense)
    Typed = Table.TransformColumnTypes(
        AsTable,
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
