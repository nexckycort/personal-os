-- Local telemetry history (only written when telemetry.history = true).
CREATE TABLE telemetry_samples (
    time       INTEGER PRIMARY KEY, -- unix millis
    cpu        REAL NOT NULL,
    mem_used   INTEGER NOT NULL,
    mem_total  INTEGER NOT NULL,
    swap_used  INTEGER NOT NULL,
    rx_bps     REAL NOT NULL,
    tx_bps     REAL NOT NULL,
    read_bps   REAL NOT NULL,
    write_bps  REAL NOT NULL,
    cpu_temp   REAL,
    battery    REAL
);
