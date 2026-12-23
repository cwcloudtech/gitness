-- Flyway runs this file before each migration.
--
-- The ids of a GitLab created before 2024 are still "integer" in many tables, "bigint" in the
-- others. The functions of V2 and V3 only suit the second ones: PostgreSQL mustn't check them
-- when it creates them, V6 replaces them with functions which suit both. A later migration which
-- creates a function turns the check on again, like V6.
SET check_function_bodies = off;
