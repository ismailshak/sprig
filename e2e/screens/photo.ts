import type { Locator, Page } from '@playwright/test';
import { photosPage } from './photos';

// One photo's own page.
export class PhotoScreen {
  constructor(private readonly page: Page) {}

  picture(): Locator {
    return this.page.getByRole('img', { name: /^Photo of / });
  }

  // The photo is a link to the full image. With JavaScript, pressing it opens
  // the lightbox instead.
  link(): Locator {
    return this.page.getByRole('link', { name: /^Photo of / });
  }

  // The dialog showing the photo over the whole screen, named after the plant.
  lightbox(): Locator {
    return this.page.getByRole('dialog', { name: /^Photo of / });
  }

  closeButton(): Locator {
    return this.lightbox().getByRole('button', { name: 'Close' });
  }

  async dragDown(distance: number): Promise<void> {
    const box = await this.lightbox().boundingBox();
    if (!box) throw new Error('dragDown: the lightbox is not on screen');
    const x = box.x + box.width / 2;
    const y = box.y + box.height / 2;
    await this.page.mouse.move(x, y);
    await this.page.mouse.down();
    await this.page.mouse.move(x, y + distance, { steps: 10 });
    await this.page.mouse.up();
  }

  // clickOutsidePhoto clicks the black between the photo and the edge of the
  // lightbox, on the side where that gap is wider. The gap is measured
  // because it depends on the photo's proportions and the screen's.
  async clickOutsidePhoto(): Promise<void> {
    const box = await this.lightbox().boundingBox();
    const photo = await this.lightbox().getByRole('img').boundingBox();
    if (!box || !photo) throw new Error('clickOutsidePhoto: the lightbox is not on screen');
    const above = photo.y - box.y;
    const beside = photo.x - box.x;
    if (Math.max(above, beside) < 2) throw new Error('clickOutsidePhoto: the photo fills the lightbox');
    const position = above >= beside ? { x: box.width / 2, y: above / 2 } : { x: beside / 2, y: box.height / 2 };
    await this.lightbox().click({ position });
  }

  // The line under the picture: when it was taken or uploaded, and by whom.
  meta(): Locator {
    return this.page.getByText(/^(Uploaded|Taken) /);
  }

  // Delete asks for confirmation. The first click replaces the button with
  // the question and the second confirms. Confirming redirects to the plant's
  // Photos page.
  async delete(): Promise<void> {
    await this.askToDelete();
    await this.foot().getByRole('button', { name: 'Delete' }).click();
    await this.page.waitForURL(photosPage);
  }

  // The confirmation's Delete button has the same accessible name as the button
  // clicked here. Waiting for the confirmation's Cancel first stops the
  // caller's next click pressing this button again before the swap lands.
  async askToDelete(): Promise<void> {
    await this.foot().getByRole('button', { name: 'Delete' }).click();
    await this.foot().getByRole('button', { name: 'Cancel' }).waitFor();
  }

  async cancelDelete(): Promise<void> {
    const cancel = this.foot().getByRole('button', { name: 'Cancel' });
    await cancel.click();
    await cancel.waitFor({ state: 'detached' });
  }

  // The confirmation and the button share this id. The server names it as
  // the swap target.
  foot(): Locator {
    return this.page.locator('#photo-foot');
  }
}
