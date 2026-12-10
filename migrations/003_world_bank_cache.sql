CREATE TABLE IF NOT EXISTS world_bank_observations (
    country_code char(2) NOT NULL,
    country_iso3 char(3) NOT NULL,
    indicator text NOT NULL,
    observation_year integer NOT NULL,
    value numeric NOT NULL,
    unit text NOT NULL DEFAULT '',
    source_url text NOT NULL,
    retrieved_at timestamptz NOT NULL,
    PRIMARY KEY (country_code, indicator, observation_year)
);

CREATE INDEX IF NOT EXISTS world_bank_observations_latest_idx
    ON world_bank_observations (country_code, indicator, observation_year DESC);
