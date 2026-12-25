-- SPDX-License-Identifier: AGPL-3.0-only
-- Throwaway fixture data for the HIG audit capture.
SET NAMES utf8mb4;
CREATE OR REPLACE USER 'auditor'@'%' IDENTIFIED BY 'auditpw-only';
GRANT ALL ON *.* TO 'auditor'@'%' WITH GRANT OPTION;
-- Anonymous local users would otherwise take precedence over the wildcard account.
CREATE OR REPLACE USER 'auditor'@'localhost' IDENTIFIED BY 'auditpw-only';
GRANT ALL ON *.* TO 'auditor'@'localhost' WITH GRANT OPTION;
CREATE DATABASE empty_shop CHARACTER SET utf8mb4;
CREATE DATABASE bookshop CHARACTER SET utf8mb4;
USE bookshop;
CREATE TABLE customers (
  id INT PRIMARY KEY AUTO_INCREMENT,
  full_name VARCHAR(120) NOT NULL,
  email VARCHAR(190) NOT NULL UNIQUE,
  city VARCHAR(80),
  note TEXT,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
INSERT INTO customers (full_name, email, city, note)
  SELECT CONCAT('Kundin Nummer ', seq), CONCAT('kunde', seq, '@example.org'),
    ELT(1 + seq % 4, 'Hamburg', 'München', 'Köln', NULL),
    IF(seq % 3 = 0, 'Liefert bitte nur werktags zwischen neun und siebzehn Uhr an den Hintereingang neben dem Fahrradschuppen.', NULL)
  FROM seq_1_to_240;
CREATE TABLE books (id INT PRIMARY KEY AUTO_INCREMENT, title VARCHAR(200) NOT NULL, price DECIMAL(8,2) NOT NULL, cover BLOB, in_stock BOOLEAN NOT NULL DEFAULT 1);
INSERT INTO books (title, price, cover, in_stock) VALUES
  ('Die Vermessung des Gartens', 18.50, X'89504E47', 1), ('Kochen ohne Plan', 24.00, NULL, 0), ('Der lange Weg nach Husum', 12.90, NULL, 1);
CREATE TABLE orders (id INT PRIMARY KEY AUTO_INCREMENT, customer_id INT NOT NULL, book_id INT NOT NULL, quantity INT NOT NULL,
  status ENUM('offen','versendet','storniert') NOT NULL DEFAULT 'offen',
  KEY idx_customer (customer_id), CONSTRAINT fk_customer FOREIGN KEY (customer_id) REFERENCES customers(id),
  CONSTRAINT fk_book FOREIGN KEY (book_id) REFERENCES books(id));
INSERT INTO orders (customer_id, book_id, quantity) SELECT 1 + seq % 200, 1 + seq % 3, 1 + seq % 5 FROM seq_1_to_60;
CREATE TABLE empty_table (id INT PRIMARY KEY, label VARCHAR(40));
CREATE TABLE quarterly_revenue_report_by_region_and_sales_channel_archive (id INT PRIMARY KEY, region_name_with_a_rather_long_column_title VARCHAR(80), net_amount_in_euro_after_discounts DECIMAL(12,2), gross_amount_in_euro_before_discounts DECIMAL(12,2), responsible_person_for_this_region VARCHAR(80), last_reviewed_by_accounting_on DATE, comment_from_controlling TEXT);
INSERT INTO quarterly_revenue_report_by_region_and_sales_channel_archive VALUES (1, 'Nordwestliches Niedersachsen und Bremen', 1234567.89, 1456789.01, 'Alexandra von Hohenstein-Waldburg', '2026-11-30', 'Vorläufig');
CREATE VIEW open_orders AS SELECT o.id, c.full_name, b.title, o.quantity FROM orders o JOIN customers c ON c.id = o.customer_id JOIN books b ON b.id = o.book_id WHERE o.status = 'offen';
CREATE TRIGGER orders_default BEFORE INSERT ON orders FOR EACH ROW SET NEW.quantity = GREATEST(NEW.quantity, 1);
CREATE PROCEDURE count_orders() SELECT COUNT(*) FROM orders;
CREATE OR REPLACE USER 'reader'@'localhost' IDENTIFIED BY 'readerpw-only';
GRANT SELECT ON bookshop.* TO 'reader'@'localhost';
CREATE OR REPLACE USER 'reader'@'%' IDENTIFIED BY 'readerpw-only';
GRANT SELECT ON bookshop.* TO 'reader'@'%';
